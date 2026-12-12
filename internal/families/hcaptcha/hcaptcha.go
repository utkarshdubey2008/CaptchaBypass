// Package hcaptcha performs the browserless hCaptcha exchange.
//
// hCaptcha only mints a token server-side. There is no client-side signing key,
// so the only way to get a token without a browser is to make the risk engine
// return "pass" instead of a challenge, then exchange that for a token:
//
//	checksiteconfig -> {"features": {...}, "pass": true}
//	getcaptcha      -> {"pass": true, "generated_pass_UUID": "<token>"}
//
// Both calls are plain form-encoded POSTs. When the engine decides pass, no
// image is issued, no proof-of-work is demanded, and no canvas is involved: the
// whole exchange is ~300 ms and two requests.
//
// When pass is not granted the response instead carries `c` (an hsw
// proof-of-work demand), which is the signal that a challenge will follow. This
// package reports that state as challenge_required rather than pretending it
// solved anything.
package hcaptcha

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

const (
	apiBase = "https://api.hcaptcha.com"

	// StatePass means the engine granted the token outright.
	StatePass = "pass"
	// StateChallenge means a proof demand was issued.
	StateChallenge = "challenge"
	// StateError means the endpoint did not answer usefully.
	StateError = "error"
)

// Config is the decoded /checksiteconfig reply.
type Config struct {
	Status      int            `json:"status"`
	Features    map[string]any `json:"features"`
	PassGranted bool           `json:"pass"`
	Proof       string         `json:"-"`
}

// State collapses the reply into the three outcomes callers act on.
func (c Config) State() string {
	switch {
	case c.Status == 200 && c.PassGranted:
		return StatePass
	case c.Status == 200 && c.Proof != "":
		return StateChallenge
	default:
		return StateError
	}
}

// Token is the decoded /getcaptcha reply.
type Token struct {
	Token     string
	ExpiresIn int
	Status    int
}

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "hcaptcha" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string { return []string{"hcaptcha", "hcaptcha_enterprise"} }

// Solve is the registry entry point for /solve/hcaptcha and friends.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	host := firstNonEmpty(req.Host, hostOf(req.URL))
	if req.SiteKey == "" || host == "" {
		return envelope.Failed("hcaptcha", "sitekey and host are required")
	}
	rqdata := req.Extra["rqdata"]
	cfg, tok, err := Acquire(ctx, host, req.SiteKey, req.Proxy, req.Extra["user_agent"], rqdata, req.Timeout)
	if err != nil {
		e := envelope.Failed("hcaptcha", err.Error())
		e.Proxy = registry.RedactProxy(req.Proxy)
		return e.Done(start)
	}
	if tok.Token == "" {
		// The engine asked for a challenge. If a browser and the vision
		// sidecar are present, answer it instead of reporting a stage.
		if req.Get("browser") != "false" && os.Getenv("CFSOLVE_BROWSER") != "0" {
			if token, berr := browserSolve(ctx, req.SiteKey, host, req.Proxy,
				time.Duration(max(req.Timeout, 60))*time.Second); berr == nil {
				e := envelope.Solved("hcaptcha", token)
				e.Method = "hcaptcha-canvas"
				e.ExpiresIn = tok.ExpiresIn
				e.Proxy = registry.RedactProxy(req.Proxy)
				e.Put("state", "browser").Put("h-captcha-response", token)
				return e.Done(start)
			}
		}
		e := envelope.Staged("hcaptcha", "engine issued a proof demand", map[string]any{
			"state":    StateChallenge,
			"status":   tok.Status,
			"features": sortedKeys(cfg.Features),
			"rqdata":   rqdata != "",
		})
		e.Proxy = registry.RedactProxy(req.Proxy)
		return e.Done(start)
	}
	e := envelope.Solved("hcaptcha", tok.Token)
	e.Method = "hcaptcha-direct"
	e.ExpiresIn = tok.ExpiresIn
	e.Proxy = registry.RedactProxy(req.Proxy)
	e.Put("state", StatePass).
		Put("h-captcha-response", tok.Token).
		Put("features", sortedKeys(cfg.Features))
	return e.Done(start)
}

// Info reports what a sitekey's config says, without attempting a pass.
func Info(ctx context.Context, host, sitekey, proxy, ua, rqdata string, timeout int) *envelope.Envelope {
	start := time.Now()
	cfg, err := CheckSiteConfig(ctx, host, sitekey, proxy, ua, rqdata, timeout)
	if err != nil {
		return envelope.Failed("hcaptcha", err.Error()).Done(start)
	}
	features := sortedKeys(cfg.Features)
	registered := len(features) > 0 && !(len(features) == 1 && features[0] == "enc_get_req")
	e := &envelope.Envelope{
		OK:     cfg.Status == 200,
		Status: "info",
		Type:   "hcaptcha",
		Detail: map[string]any{
			"sitekey":    sitekey,
			"host":       host,
			"status":     cfg.Status,
			"features":   features,
			"pass":       cfg.PassGranted,
			"registered": registered,
		},
	}
	e.Proxy = registry.RedactProxy(proxy)
	return e.Done(start)
}

// Acquire runs the full passive exchange.
func Acquire(ctx context.Context, host, sitekey, proxy, ua, rqdata string, timeout int) (Config, Token, error) {
	cfg, err := CheckSiteConfig(ctx, host, sitekey, proxy, ua, rqdata, timeout)
	if err != nil {
		return cfg, Token{}, err
	}
	if cfg.State() != StatePass {
		return cfg, Token{Status: cfg.Status}, nil
	}
	tok, err := GetCaptcha(ctx, host, sitekey, cfg.Proof, proxy, ua, rqdata, timeout)
	return cfg, tok, err
}

// CheckSiteConfig asks the engine whether this client may skip the challenge.
//
// rqdata is the enterprise binding string the merchant's checkout hands to the
// widget. When present the engine scores the request against it, and a token
// minted without it does not validate against that checkout.
func CheckSiteConfig(ctx context.Context, host, sitekey, proxy, ua, rqdata string, timeout int) (Config, error) {
	var cfg Config
	q := url.Values{}
	q.Set("host", host)
	q.Set("sitekey", sitekey)
	q.Set("sc", "1")
	q.Set("swa", "1")
	q.Set("spst", "0")
	if rqdata != "" {
		q.Set("rqdata", rqdata)
	}
	status, body, err := post(ctx, "/checksiteconfig?"+q.Encode(), nil, host, proxy, ua, timeout)
	cfg.Status = status
	if err != nil {
		return cfg, err
	}
	var doc struct {
		Features map[string]any `json:"features"`
		Pass     bool           `json:"pass"`
		C        map[string]any `json:"c"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return cfg, nil
	}
	cfg.Features = doc.Features
	cfg.PassGranted = doc.Pass
	if req, ok := doc.C["req"].(string); ok {
		cfg.Proof = req
	}
	return cfg, nil
}

// GetCaptcha redeems a granted pass for the token the page would put in the
// textarea.
func GetCaptcha(ctx context.Context, host, sitekey, proof, proxy, ua, rqdata string, timeout int) (Token, error) {
	form := url.Values{}
	form.Set("host", host)
	form.Set("sitekey", sitekey)
	form.Set("sc", "1")
	form.Set("swa", "1")
	if rqdata != "" {
		form.Set("rqdata", rqdata)
	}
	if proof != "" {
		form.Set("c", proof)
	}
	status, body, err := post(ctx, "/getcaptcha/"+url.PathEscape(sitekey), form, host, proxy, ua, timeout)
	tok := Token{Status: status}
	if err != nil {
		return tok, err
	}
	var doc struct {
		Pass      bool   `json:"pass"`
		UUID      string `json:"generated_pass_UUID"`
		Expiry    int    `json:"expiration"`
		ErrorCode string `json:"error-codes"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return tok, fmt.Errorf("getcaptcha returned no JSON (status %d)", status)
	}
	tok.Token = doc.UUID
	tok.ExpiresIn = doc.Expiry
	return tok, nil
}

func post(ctx context.Context, path string, form url.Values, host, proxy, ua string, timeout int) (int, []byte, error) {
	client, err := httpx.Borrow(proxy, firstNonEmpty(ua, httpx.DefaultUA))
	if err != nil {
		return 0, nil, err
	}
	headers := map[string]string{
		"Accept":          "application/json, application/octet-stream",
		"Accept-Language": "en-US,en;q=0.9",
		"Origin":          "https://" + host,
		"Referer":         "https://" + host + "/",
	}
	if form == nil {
		form = url.Values{}
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := client.PostForm(tctx, apiBase+path, form, headers)
	if err != nil {
		return 0, nil, err
	}
	return resp.Status, resp.Body, nil
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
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
	return u.Hostname()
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
