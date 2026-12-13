// Package awswaf handles the AWS WAF challenge branch over plain HTTPS.
//
// AWS WAF answers a request that has no valid aws-waf-token cookie with one of
// two interstitials:
//
//   - 202 and x-amzn-waf-action: challenge — a silent proof demand
//   - 405 and x-amzn-waf-action: captcha   — the visual puzzle
//
// Both pages embed window.gokuProps (key, iv, context) and load scripts from a
// per-customer host shaped like:
//
//	https://<id>.edge.sdk.awswaf.com/<a>/<b>/challenge.js
//
// The challenge exchange lives beside the script, in the same folder:
//
//	GET  <base>/inputs?client=browser
//	     -> {"challenge":{"input":…,"region":…},"challenge_type":…}
//
//	POST <base>/mp_verify?region=<region>
//	     multipart/form-data with solution_metadata (JSON) and solution_data
//	     (base64). A 200 carries {"token": "<aws-waf-token value>"}.
//
// What the endpoint actually checks, measured against a live interstitial:
//
//   - client must be "Browser"; anything else is 400 Invalid request.
//   - signals must carry a real collector blob in signals[0].value.Present. A
//     valid but empty blob returns 200 with a short token the protected site
//     rejects (403). The token is only as good as the signal that produced it.
//   - checksum must match the collector output. Sending 00000000 also returns
//     200 with a token the site rejects.
//   - solution_data must be the solution buffer of that session.
//
// The consequence is the honest contract this package ships: hand signals,
// checksum and solution_data (captured once from any browser on an AWS WAF page)
// and the route mints a usable token; without them it returns the handshake
// material as challenge_required and never a fake token.
package awswaf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/url"
	"regexp"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

const (
	actionHeader  = "x-amzn-waf-action"
	tokenCookie   = "aws-waf-token"
	browserClient = "Browser"
	defaultClient = "browser"
)

var (
	// <id>.sdk.awswaf.com carries the silent challenge, <id>.captcha.awswaf.com
	// the visual one. Both spellings appear in the wild, with and without edge.
	scriptRe = regexp.MustCompile(`(?i)<script[^>]+src=["'](https://[^"']*awswaf\.com[^"']*?/(challenge|captcha|jsapi)\.js)["']`)
	gokuRe   = regexp.MustCompile(`(?s)gokuProps\s*=\s*(\{.*?\})\s*;?\s*(?:</script>|$)`)
	fieldRe  = regexp.MustCompile(`["']?(key|iv|context)["']?\s*:\s*["']([^"']*)["']`)
	tokenRe  = regexp.MustCompile(`^[A-Za-z0-9+/=_:.\-]{64,}$`)
)

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "awswaf" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string { return []string{"awswaf", "awswaf_token", "aws_waf"} }

// Interstitial is the parsed challenge page.
type Interstitial struct {
	Goku      map[string]string
	Scripts   map[string]string
	TokenHost string
}

// Solve is the registry entry point.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	page := firstNonEmpty(req.URL, req.Host)
	origin := ""
	if page != "" {
		origin = "https://" + hostOf(page)
	}
	ua := req.Get("user_agent")

	if visualMode(req) {
		return solveVisual(ctx, req, page, ua, start)
	}

	tokenHost := firstNonEmpty(req.Get("token_host"), req.Get("token_base"))
	if tokenHost == "" {
		if script := req.Get("challenge_script"); script != "" {
			tokenHost = TokenBase(script)
		}
	}

	detail := map[string]any{}
	goku := map[string]string{}

	if tokenHost == "" {
		if page == "" {
			return envelope.Failed("awswaf", "aws waf needs url, domain, token_host or challenge_script").Done(start)
		}
		status, html, headers, err := FetchPage(ctx, page, req.Proxy, ua, req.Timeout)
		if err != nil {
			return envelope.Failed("awswaf", err.Error()).Done(start)
		}
		found := ParseInterstitial(html)
		detail["page_status"] = status
		detail["waf_action"] = headers[actionHeader]
		detail["scripts"] = found.Scripts
		for k, v := range found.Goku {
			if _, taken := goku[k]; !taken {
				goku[k] = v
			}
		}
		tokenHost = found.TokenHost
		if tokenHost == "" {
			e := envelope.Failed("awswaf", "the page carries no awswaf challenge script")
			e.Detail = mergeDetail(detail, map[string]any{
				"head": truncate(html, 200),
				"hint": "the page is not behind an AWS WAF challenge, or the challenge is served to a browser only",
			})
			return e.Done(start)
		}
	}

	base, err := httpBase(tokenHost)
	if err != nil {
		return envelope.Failed("awswaf", err.Error()).Done(start)
	}

	hasMaterial := req.Get("signals") != "" && (req.Get("solution_data") != "" || req.Get("checksum") != "")

	challenge := map[string]any{}
	ticket := req.Get("challenge_input")
	region := req.Get("region")
	if ticket != "" {
		challenge = map[string]any{
			"input":  ticket,
			"region": region,
			"hmac":   req.Get("hmac"),
		}
		detail["inputs"] = map[string]any{
			"challenge":   challenge,
			"_token_host": base,
			"_verify_url": base + "/mp_verify",
		}
	} else {
		got, err := Inputs(ctx, base, firstNonEmpty(req.Get("client"), defaultClient), req.Proxy, ua, origin, req.Timeout)
		if err != nil {
			e := envelope.Failed("awswaf", err.Error())
			e.Detail = detail
			return e.Done(start)
		}
		if c, ok := got["challenge"].(map[string]any); ok {
			challenge = c
		}
		detail["inputs"] = stripPrivate(got)
		detail["challenge_type"] = got["challenge_type"]
		detail["difficulty"] = got["difficulty"]
		detail["inputs_url"] = got["_inputs_url"]
		detail["verify_url"] = got["_verify_url"]
	}

	domain := firstNonEmpty(req.Get("domain"), req.Get("host"), hostOf(page))

	common := map[string]any{
		"token_host": base,
		"region":     challenge["region"],
		"domain":     domain,
		"cookie":     tokenCookie,
		"goku":       nilIfEmpty(goku),
	}
	for k, v := range detail {
		common[k] = v
	}

	input, _ := challenge["input"].(string)
	if input == "" {
		common["challenge_required"] = true
		e := envelope.Staged("awswaf", "no challenge ticket was issued", common)
		return e.Done(start)
	}

	if !hasMaterial {
		common["challenge_required"] = true
		common["challenge_input"] = input
		common["needs"] = []string{"signals", "checksum", "solution_data"}
		common["note"] = "mp_verify returns 200 with a short token when the collector blob is missing or empty, and the protected site rejects that token (403). Supply the three fields from any browser session on an AWS WAF page."
		e := envelope.Staged("awswaf", "the challenge needs a browser collector blob", common)
		return e.Done(start)
	}

	reply, err := Verify(ctx, base, challenge, VerifyOptions{
		Signals:       json.RawMessage(req.Get("signals")),
		Checksum:      req.Get("checksum"),
		SolutionData:  req.Get("solution_data"),
		Domain:        domain,
		Client:        firstNonEmpty(req.Get("waf_client"), browserClient),
		Metrics:       json.RawMessage(req.Get("metrics")),
		ExistingToken: json.RawMessage(req.Get("existing_token")),
		Proxy:         req.Proxy,
		UserAgent:     ua,
		Origin:        origin,
		Timeout:       req.Timeout,
	})
	if err != nil {
		e := envelope.Failed("awswaf", err.Error())
		e.Detail = common
		return e.Done(start)
	}

	token := tokenOf(reply)
	if token == "" {
		common["reply"] = stripPrivate(reply)
		common["_status"] = reply["_status"]
		e := envelope.Failed("awswaf", "mp_verify did not return a token")
		e.Detail = common
		return e.Done(start)
	}

	e := envelope.Solved("awswaf", token)
	e.Method = "awswaf-mp_verify"
	e.Cookies = map[string]string{tokenCookie: token}
	e.Proxy = registry.RedactProxy(req.Proxy)
	e.Detail = map[string]any{
		"token_host":     base,
		"region":         challenge["region"],
		"domain":         domain,
		"cookie":         tokenCookie,
		"challenge_type": detail["challenge_type"],
		"difficulty":     detail["difficulty"],
	}
	return e.Done(start)
}

// VerifyOptions is the collector material a mint needs.
type VerifyOptions struct {
	Signals       json.RawMessage
	Checksum      string
	SolutionData  string
	Domain        string
	Client        string
	Metrics       json.RawMessage
	ExistingToken json.RawMessage
	Proxy         string
	UserAgent     string
	Origin        string
	Timeout       int
}

// ParseInterstitial pulls gokuProps and the awswaf script URLs out of a page.
func ParseInterstitial(html string) Interstitial {
	out := Interstitial{Goku: map[string]string{}, Scripts: map[string]string{}}
	body := html

	blob := ""
	if m := gokuRe.FindStringSubmatch(body); len(m) > 1 {
		blob = m[1]
	} else if at := strings.Index(body, "gokuProps"); at >= 0 {
		if brace := strings.IndexByte(body[at:], '{'); brace >= 0 {
			start := at + brace
			if end := matchBrace(body, start); end > start {
				blob = body[start:end]
			}
		}
	}
	if blob != "" {
		for _, hit := range fieldRe.FindAllStringSubmatch(blob, -1) {
			out.Goku[hit[1]] = hit[2]
		}
	}

	for _, hit := range scriptRe.FindAllStringSubmatch(body, -1) {
		kind := strings.ToLower(hit[2])
		if _, taken := out.Scripts[kind]; !taken {
			out.Scripts[kind] = hit[1]
		}
	}
	if script, ok := out.Scripts["challenge"]; ok {
		out.TokenHost = TokenBase(script)
	}
	return out
}

// TokenBase turns …/a/b/challenge.js into …/a/b; the endpoints are siblings.
func TokenBase(scriptURL string) string {
	raw := strings.TrimSpace(scriptURL)
	if raw == "" {
		return ""
	}
	head, _, tail := rpartition(raw, "/")
	switch strings.ToLower(tail) {
	case "challenge.js", "captcha.js", "jsapi.js":
		return head
	}
	return strings.TrimRight(raw, "/")
}

// FetchPage GETs a protected page and keeps the body even on 202 / 405 / 403.
func FetchPage(ctx context.Context, target, proxy, ua string, timeout int) (int, string, map[string]string, error) {
	client, err := httpx.Borrow(proxy, firstNonEmpty(ua, httpx.DefaultUA))
	if err != nil {
		return 0, "", nil, err
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := client.Get(tctx, target, map[string]string{
		"Accept": "text/html,application/xhtml+xml",
	})
	if err != nil {
		return 0, "", nil, fmt.Errorf("page fetch failed: %w", err)
	}
	headers := map[string]string{}
	for k, v := range resp.Header {
		if len(v) > 0 {
			headers[strings.ToLower(k)] = v[0]
		}
	}
	return resp.Status, resp.Text(), headers, nil
}

// Inputs performs one /inputs round trip.
func Inputs(ctx context.Context, tokenHost, client, proxy, ua, origin string, timeout int) (map[string]any, error) {
	base, err := httpBase(tokenHost)
	if err != nil {
		return nil, err
	}
	target := base + "/inputs?client=" + url.QueryEscape(client)
	headers := map[string]string{"Accept": "*/*"}
	if origin != "" {
		headers["Origin"] = origin
		headers["Referer"] = strings.TrimSuffix(origin, "/") + "/"
	}
	sess, err := httpx.Borrow(proxy, firstNonEmpty(ua, httpx.DefaultUA))
	if err != nil {
		return nil, err
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := sess.Get(tctx, target, headers)
	if err != nil {
		return nil, fmt.Errorf("inputs request failed: %w", err)
	}
	if resp.Status >= 400 {
		return nil, fmt.Errorf("inputs was refused (status %d)", resp.Status)
	}
	var body map[string]any
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("inputs returned no JSON (status %d)", resp.Status)
	}
	body["_inputs_url"] = target
	body["_verify_url"] = base + "/mp_verify"
	body["_token_host"] = base
	return body, nil
}

// Verify posts /mp_verify with the assembled metadata.
func Verify(ctx context.Context, tokenHost string, challenge map[string]any, opt VerifyOptions) (map[string]any, error) {
	base, err := httpBase(tokenHost)
	if err != nil {
		return nil, err
	}
	ticket, _ := challenge["input"].(string)
	if ticket == "" {
		return nil, fmt.Errorf("challenge input is required")
	}
	region, _ := challenge["region"].(string)
	hmac, _ := challenge["hmac"].(string)

	signals := opt.Signals
	if len(signals) == 0 {
		signals = json.RawMessage(`[{"name":"Zoey","value":{"Present":""}}]`)
	}
	metrics := opt.Metrics
	if len(metrics) == 0 {
		metrics = json.RawMessage(`[]`)
	}
	existing := opt.ExistingToken
	if len(existing) == 0 {
		existing = json.RawMessage(`null`)
	}

	meta := struct {
		Challenge     map[string]string `json:"challenge"`
		Signals       json.RawMessage   `json:"signals"`
		Metrics       json.RawMessage   `json:"metrics"`
		Checksum      string            `json:"checksum"`
		Domain        string            `json:"domain"`
		ExistingToken json.RawMessage   `json:"existing_token"`
		Client        string            `json:"client"`
		Solution      any               `json:"solution"`
	}{
		Challenge:     map[string]string{"input": ticket, "hmac": hmac, "region": region},
		Signals:       signals,
		Metrics:       metrics,
		Checksum:      opt.Checksum,
		Domain:        opt.Domain,
		ExistingToken: existing,
		Client:        opt.Client,
		Solution:      nil,
	}
	if meta.Client == "" {
		meta.Client = browserClient
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("solution_metadata", string(metaJSON)); err != nil {
		return nil, err
	}
	if err := writer.WriteField("solution_data", opt.SolutionData); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	target := base + "/mp_verify?region=" + url.QueryEscape(region)
	headers := map[string]string{
		"Content-Type": writer.FormDataContentType(),
		"Accept":       "*/*",
	}
	if opt.Origin != "" {
		headers["Origin"] = opt.Origin
		headers["Referer"] = strings.TrimSuffix(opt.Origin, "/") + "/"
	}
	sess, err := httpx.Borrow(opt.Proxy, firstNonEmpty(opt.UserAgent, httpx.DefaultUA))
	if err != nil {
		return nil, err
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(opt.Timeout, 10))*time.Second)
	defer cancel()
	resp, err := sess.PostRaw(tctx, target, buf.Bytes(), headers)
	if err != nil {
		return nil, fmt.Errorf("mp_verify failed: %w", err)
	}

	out := map[string]any{"_status": resp.Status, "_verify_url": target}
	var decoded map[string]any
	if err := json.Unmarshal(resp.Body, &decoded); err == nil {
		for k, v := range decoded {
			out[k] = v
		}
	} else {
		out["_head"] = truncate(resp.Text(), 240)
	}
	return out, nil
}

func tokenOf(body map[string]any) string {
	for _, key := range []string{"token", "existing_token"} {
		if v, ok := body[key].(string); ok && tokenRe.MatchString(v) {
			return v
		}
	}
	return ""
}

func httpBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("token host is required")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	return strings.TrimRight(raw, "/"), nil
}

func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Hostname() != "" {
		return u.Hostname()
	}
	return strings.SplitN(u.Path, "/", 2)[0]
}

// matchBrace returns the index just past the closing brace of the object that
// starts at `start`, honouring nested braces and quoted strings.
func matchBrace(s string, start int) int {
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

func rpartition(s, sep string) (string, string, string) {
	at := strings.LastIndex(s, sep)
	if at < 0 {
		return "", "", s
	}
	return s[:at], sep, s[at+len(sep):]
}

func mergeDetail(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func stripPrivate(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if strings.HasPrefix(k, "_") {
			continue
		}
		out[k] = v
	}
	return out
}

func nilIfEmpty(m map[string]string) any {
	if len(m) == 0 {
		return nil
	}
	return m
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
