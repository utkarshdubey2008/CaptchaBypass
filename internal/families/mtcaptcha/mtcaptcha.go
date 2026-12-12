// Package mtcaptcha retrieves an MTCaptcha challenge over plain HTTPS.
//
// Recovered wire:
//
//	GET /mtcv1/api/getchallenge.json
//	    ?sk=<sitekey>&bd=<base-domain>&rt=<epoch_ms>
//	    &tsh=TH[83568921fa4dc8f6b855adf836d4ef49]&act=<action>
//	    &ss=S<uuid4>&lf=1&tl=%24&lg=en&tp=s
//
//	-> {"schema":"mt.v1.01","code":1200,
//	    "result":{"context":{...},
//	              "challenge":{"ct":"c1(6.<blob>.en,s,<wait>)","ctttl":900,
//	                           "hasTextChlg":true,"textChlg":{"textlen":6},
//	                           "hasFoldChlg":true,"foldChlg":{...},
//	                           "hasWaitChlg":true,"waitChlg":{"time":"..."}}}}
//
// tsh is a build constant, identical across sessions, so it is pinned here. ss
// is a per-session id. rt is a millisecond timestamp. The ct handle is passed to
// getimage.json with its parentheses literal and only the commas
// percent-encoded; anything stricter is rejected.
//
// Reply codes seen in the wild: 1200 success, 1400 malformed, 1432 the session
// has to clear a fold challenge before an image is served.
package mtcaptcha

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

const (
	base = "https://service.mtcaptcha.com/mtcv1/api"
	tsh  = "TH%5B83568921fa4dc8f6b855adf836d4ef49%5D"

	// CodeOK is the success reply.
	CodeOK = 1200
	// CodeBadRequest is a malformed request.
	CodeBadRequest = 1400
	// CodeGated means the session must clear a fold challenge first.
	CodeGated = 1432
)

var codeNames = map[int]string{
	CodeOK:         "ok",
	CodeBadRequest: "malformed_request",
	CodeGated:      "session_gated",
}

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "mtcaptcha" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string { return []string{"mtcaptcha"} }

// Solve is the registry entry point.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	if req.SiteKey == "" {
		return envelope.Failed("mtcaptcha", "sitekey is required for MTCaptcha").Done(start)
	}
	page := req.URL
	if page == "" && req.Host != "" {
		page = "https://" + req.Host
	}

	handle, err := Challenge(ctx, req.SiteKey, page, firstNonEmpty(req.Action, "login"),
		req.Proxy, req.Get("user_agent"), req.Timeout)
	if err != nil {
		e := envelope.Failed("mtcaptcha", err.Error())
		e.Proxy = registry.RedactProxy(req.Proxy)
		return e.Done(start)
	}

	if token := firstNonEmpty(handle.Token); token != "" {
		e := envelope.Solved("mtcaptcha", token)
		e.Method = "mtcaptcha-token"
		e.Detail = map[string]any{"schema": handle.Schema, "code": handle.Code}
		e.Proxy = registry.RedactProxy(req.Proxy)
		return e.Done(start)
	}

	ch := handle.Challenge
	gates := map[string]bool{
		"text": truthy(ch["hasTextChlg"]),
		"fold": truthy(ch["hasFoldChlg"]),
		"wait": truthy(ch["hasWaitChlg"]),
	}
	textLength := 0
	if t, ok := ch["textChlg"].(map[string]any); ok {
		textLength = intOf(t["textlen"])
	}
	detail := map[string]any{
		"code":        handle.Code,
		"code_name":   codeNames[handle.Code],
		"gates":       gates,
		"text_length": textLength,
		"ttl":         ch["ctttl"],
		"session_id":  handle.SessionID,
		"ct":          ch["ct"],
	}

	imageReady := false
	if gates["text"] {
		pic, err := Image(ctx, handle, req.Proxy, req.Get("user_agent"), req.Timeout)
		if err != nil {
			detail["image_ready"] = false
			detail["image_error"] = err.Error()
		} else if pic.ImageBase64 != "" {
			imageReady = true
			detail["image_base64"] = pic.ImageBase64
			detail["image_format"] = pic.Format
			detail["image_ready"] = true
		} else {
			detail["image_ready"] = false
			detail["image_code"] = pic.Code
			detail["image_code_name"] = codeNames[pic.Code]
		}
	}
	detail["challenge_required"] = !imageReady

	e := envelope.Staged("mtcaptcha", "a challenge was issued instead of a token", detail)
	e.Proxy = registry.RedactProxy(req.Proxy)
	return e.Done(start)
}

// Handle is an open MTCaptcha session.
type Handle struct {
	Code      int
	Schema    string
	SiteKey   string
	SessionID string
	Context   map[string]any
	Challenge map[string]any
	Token     string
	client    *httpx.Client
	page      string
}

// Picture is the decoded getimage reply.
type Picture struct {
	Code        int
	ImageBase64 string
	Format      string
}

// Challenge opens a session and reads the challenge description.
func Challenge(ctx context.Context, sitekey, page, action, proxy, ua string, timeout int) (*Handle, error) {
	client, err := httpx.Borrow(proxy, firstNonEmpty(ua, httpx.DefaultUA))
	if err != nil {
		return nil, err
	}
	sessionID := "S" + uuid4()
	params := []string{
		"sk=" + sitekey,
		"bd=" + baseDomain(page),
		"rt=" + strconv.FormatInt(time.Now().UnixMilli(), 10),
		"tsh=" + tsh,
		"act=" + firstNonEmpty(action, "login"),
		"ss=" + sessionID,
		"lf=1",
		"tl=%24",
		"lg=en",
		"tp=s",
	}
	body, err := call(ctx, client, page, "getchallenge", strings.Join(params, "&"), timeout)
	if err != nil {
		return nil, err
	}

	result, _ := body["result"].(map[string]any)
	challenge, _ := result["challenge"].(map[string]any)
	context, _ := result["context"].(map[string]any)
	token, _ := result["token"].(string)
	if token == "" {
		if alt, ok := result["mtcaptcha"].(string); ok {
			token = alt
		}
	}
	h := &Handle{
		Code:      intOf(body["code"]),
		Schema:    stringOf(body["schema"]),
		SiteKey:   sitekey,
		SessionID: sessionID,
		Context:   context,
		Challenge: challenge,
		Token:     token,
		client:    client,
		page:      page,
	}
	return h, nil
}

// Image asks for the text challenge image on an already-opened session.
func Image(ctx context.Context, h *Handle, proxy, ua string, timeout int) (*Picture, error) {
	ct := stringOf(h.Challenge["ct"])
	if ct == "" {
		return nil, fmt.Errorf("session has no ct handle")
	}
	params := []string{
		"sk=" + h.SiteKey,
		"ct=" + strings.ReplaceAll(ct, ",", "%2C"),
		"fa=%24",
		"ss=" + h.SessionID,
	}
	body, err := call(ctx, h.client, h.page, "getimage", strings.Join(params, "&"), timeout)
	if err != nil {
		return nil, err
	}
	result, _ := body["result"].(map[string]any)
	img, _ := result["img"].(map[string]any)
	return &Picture{
		Code:        intOf(body["code"]),
		ImageBase64: stringOf(img["image64"]),
		Format:      stringOf(img["format"]),
	}, nil
}

func call(ctx context.Context, client *httpx.Client, page, path, query string, timeout int) (map[string]any, error) {
	target := base + "/" + path + ".json?" + query
	headers := refererHeaders(page)
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := client.Get(tctx, target, headers)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %w", path, err)
	}
	var body map[string]any
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("%s returned no JSON (status %d)", path, resp.Status)
	}
	return body, nil
}

// baseDomain is the full host the widget was loaded on, port stripped.
func baseDomain(page string) string {
	raw := strings.TrimSpace(page)
	if raw == "" {
		return "localhost"
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "localhost"
	}
	host := u.Hostname()
	if host == "" {
		return "localhost"
	}
	return host
}

func refererHeaders(page string) map[string]string {
	raw := strings.TrimSpace(page)
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	return map[string]string{
		"Referer": raw,
		"Origin":  u.Scheme + "://" + u.Host,
	}
}

func uuid4() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(buf)
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32]
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	case float64:
		return t != 0
	default:
		return false
	}
}

func intOf(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case string:
		n, _ := strconv.Atoi(t)
		return n
	default:
		return 0
	}
}

func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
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
