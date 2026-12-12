// Package recaptcha mints reCAPTCHA tokens over plain HTTPS.
//
// No browser, no widget, no image grid. The anchor and the reload endpoint form
// a two-step handshake whose request format is entirely client-side, so a token
// can be minted with two HTTP requests. Measured on live keys: 0.1-0.3 s.
//
// The handshake, as recovered from the wire:
//
//  1. GET /recaptcha/api2/anchor with
//     k      sitekey
//     co     base64url of the page origin, unpadded and terminated with a dot
//     v      release id, taken from api.js?render=<key>
//     size   "normal" for a v2 checkbox key, "invisible" otherwise
//     anchor-ms / execute-ms / ovv / cb
//
//     A key that accepts the origin answers with recaptcha.anchor.Main.init
//     carrying a session token that starts 03AFcWeA. A key that rejects it
//     answers with recaptcha.anchor.ErrorMain.init and "Invalid domain".
//
//  2. POST /recaptcha/api2/reload?k=<sitekey> with
//     Content-Type: application/x-protobuffer and a protobuf body:
//
//     field 1  release id
//     field 2  the 03AFcWeA session token from step 1
//     field 5  numeric nonce, sent as a decimal string
//     field 6  flow marker: "fi" for a v2 checkbox, "q" for v3/enterprise
//     field 8  action name (v3 / Enterprise only)
//     field 14 sitekey
//
//     The reply is ")]}'" followed by a JSON array whose element 1 is the
//     token. The browser sends ~7 KB of interaction telemetry in fields 16 and
//     20; the server does not require it, and the short body mints the same
//     token the full body does. Omitting it is the bypass: nothing about the
//     user, the pointer, the timing or the page is transmitted, so there is
//     nothing to score and nothing to challenge.
package recaptcha

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

const (
	apiBase        = "https://www.google.com/recaptcha/api2"
	enterpriseBase = "https://www.google.com/recaptcha/enterprise"
	apiJS          = "https://www.google.com/recaptcha/api.js?render="
	enterpriseJS   = "https://www.google.com/recaptcha/enterprise.js?render="

	defaultVersion = "iIMlVqyIGPIhVKfa-y7tyNNN"
	flagCheckbox   = "fi"
	flagExecute    = "q"
)

var sessionRe = regexp.MustCompile(`03AFcWeA[A-Za-z0-9_\-]{100,}`)

// Options is the input to one mint.
type Options struct {
	SiteKey    string
	Origin     string
	Enterprise bool
	Invisible  bool
	Action     string
	Proxy      string
	UserAgent  string
	Version    string
	Timeout    time.Duration
}

// Result is what the caller gets back.
type Result struct {
	Token   string  `json:"token"`
	Size    string  `json:"size"`
	Flag    string  `json:"flag"`
	Version string  `json:"version"`
	Origin  string  `json:"origin"`
	Elapsed float64 `json:"elapsed"`
}

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "recaptcha" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string {
	return []string{"recaptcha", "recaptcha_v2", "recaptcha_v3", "recaptcha_invisible", "recaptcha_enterprise"}
}

// Solve is the registry entry point.
func (s Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	origin := req.URL
	if origin == "" {
		origin = req.Host
	}
	if req.SiteKey == "" {
		return envelope.Failed("recaptcha", "sitekey is required")
	}
	if origin == "" {
		return envelope.Failed("recaptcha", "url or host is required")
	}

	mode := strings.ToLower(req.Extra["mode"])
	if mode == "" {
		mode = strings.ToLower(req.Type)
	}
	enterprise := req.Extra["enterprise"] == "true" || strings.Contains(mode, "enterprise")
	invisible := req.Extra["invisible"] == "true" || strings.Contains(mode, "invisible") ||
		strings.Contains(mode, "v3") || enterprise

	out, err := Pass(ctx, Options{
		SiteKey:    req.SiteKey,
		Origin:     origin,
		Enterprise: enterprise,
		Invisible:  invisible,
		Action:     firstNonEmpty(req.Action, "submit"),
		Proxy:      req.Proxy,
		UserAgent:  req.Extra["user_agent"],
		Version:    req.Extra["version"],
		Timeout:    time.Duration(max(req.Timeout, 10)) * time.Second,
	})
	if err != nil {
		// A key that insists on a painted grid cannot be cleared over HTTPS.
		// Fall through to the browser path when one is available, unless the
		// caller opted out or the failure was about the key/origin itself.
		wantBrowser := req.Get("browser") == "true" ||
			(strings.Contains(err.Error(), "no token") && req.Get("browser") != "false")
		if wantBrowser && os.Getenv("CFSOLVE_BROWSER") != "0" && !invisible {
			if out, berr := browserSolve(ctx, Options{
				SiteKey:    req.SiteKey,
				Origin:     origin,
				Enterprise: enterprise,
				Invisible:  invisible,
				Action:     firstNonEmpty(req.Action, "submit"),
				Proxy:      req.Proxy,
				Timeout:    time.Duration(max(req.Timeout, 30)) * time.Second,
			}); berr == nil {
				e := envelope.Completed("recaptcha", out.Token)
				e.Method = "browser-grid"
				e.Proxy = registry.RedactProxy(req.Proxy)
				e.Put("flow", out.Flag).Put("origin", out.Origin).Put("len", len(out.Token))
				return e.Done(start)
			}
		}
		e := envelope.Failed("recaptcha", err.Error())
		e.Proxy = registry.RedactProxy(req.Proxy)
		return e.Done(start)
	}

	e := envelope.Completed("recaptcha", out.Token)
	e.Method = "browserless-reload"
	e.Proxy = registry.RedactProxy(req.Proxy)
	e.Put("flow", out.Flag).
		Put("anchor_size", out.Size).
		Put("release", out.Version).
		Put("origin", out.Origin).
		Put("len", len(out.Token))
	return e.Done(start)
}

// Pass mints a token through anchor + reload.
func Pass(ctx context.Context, opt Options) (Result, error) {
	var out Result
	started := time.Now()
	if opt.SiteKey == "" {
		return out, fmt.Errorf("sitekey is required")
	}
	origin, err := originOf(opt.Origin)
	if err != nil {
		return out, err
	}
	if origin == "" {
		return out, fmt.Errorf("origin is required")
	}
	ua := firstNonEmpty(opt.UserAgent, httpx.DefaultUA)
	sess, err := httpx.Borrow(opt.Proxy, ua)
	if err != nil {
		return out, fmt.Errorf("client: %w", err)
	}

	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	version := opt.Version
	if version == "" {
		version = releaseVersion(ctx, sess, opt.SiteKey, opt.Enterprise)
	}

	base := apiBase
	if opt.Enterprise {
		base = enterpriseBase
	}
	size := "normal"
	flag := flagCheckbox
	if opt.Invisible || opt.Enterprise {
		size = "invisible"
		flag = flagExecute
	}

	q := url.Values{}
	q.Set("ar", "1")
	q.Set("k", opt.SiteKey)
	q.Set("co", encodeCO(origin))
	q.Set("hl", "en")
	q.Set("v", version)
	q.Set("size", size)
	q.Set("anchor-ms", "20000")
	q.Set("execute-ms", "30000")
	q.Set("ovv", "CADq00gF")
	q.Set("cb", randomToken())
	anchorURL := base + "/anchor?" + q.Encode()

	resp, err := sess.Get(ctx, anchorURL, map[string]string{"Referer": origin + "/"})
	if err != nil {
		httpx.Discard(opt.Proxy, ua)
		return out, fmt.Errorf("anchor request failed: %w", err)
	}
	body := resp.Text()
	if strings.Contains(body, "Invalid domain for site key") {
		return out, fmt.Errorf("the key is not allowlisted for %s", origin)
	}
	if strings.Contains(body, "ErrorMain") && !strings.Contains(body, "Main.init") {
		return out, fmt.Errorf("anchor returned an error page")
	}
	hit := sessionRe.FindString(body)
	if hit == "" {
		return out, fmt.Errorf("anchor returned no session token (%d bytes)", len(body))
	}

	fields := make([]byte, 0, 256+len(hit))
	fields = append(fields, pField(1, version)...)
	fields = append(fields, pField(2, hit)...)
	fields = append(fields, pField(5, nonce())...)
	fields = append(fields, pField(6, flag)...)
	if flag == flagExecute {
		action := opt.Action
		if action == "" {
			action = "submit"
		}
		fields = append(fields, pField(8, action)...)
		fields = append(fields, pField(14, opt.SiteKey)...)
		fields = append(fields, pVarintField(28, 20000)...)
		fields = append(fields, pVarintField(29, 30000)...)
	} else {
		fields = append(fields, pField(14, opt.SiteKey)...)
	}

	reloadURL := base + "/reload?k=" + url.QueryEscape(opt.SiteKey)
	rr, err := sess.PostRaw(ctx, reloadURL, fields, map[string]string{
		"Content-Type": "application/x-protobuffer",
		"Referer":      base + "/bf",
	})
	if err != nil {
		httpx.Discard(opt.Proxy, ua)
		return out, fmt.Errorf("reload request failed: %w", err)
	}

	text := rr.Text()
	payload := text
	if strings.HasPrefix(text, ")]}'") {
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			payload = text[i+1:]
		}
	}
	var arr []any
	if err := json.Unmarshal([]byte(payload), &arr); err != nil {
		return out, fmt.Errorf("reload returned unparsable data (%.80q)", text)
	}
	token, _ := arr[1].(string)
	if len(token) < 50 {
		trailer := ""
		if len(arr) > 6 {
			trailer = fmt.Sprint(arr[6])
		}
		return out, fmt.Errorf("reload issued no token (size=%s flag=%s trailer=%s)", size, flag, trailer)
	}

	out.Token = token
	out.Size = size
	out.Flag = flag
	out.Version = version
	out.Origin = origin
	out.Elapsed = round2(time.Since(started))
	return out, nil
}

// releaseVersion reads the release id the key is served from the loader script.
func releaseVersion(ctx context.Context, sess *httpx.Client, sitekey string, enterprise bool) string {
	base := apiJS
	if enterprise {
		base = enterpriseJS
	}
	resp, err := sess.Get(ctx, base+sitekey, nil)
	if err != nil || resp == nil {
		return defaultVersion
	}
	text := resp.Text()
	const marker = "releases/"
	at := strings.Index(text, marker)
	if at < 0 {
		return defaultVersion
	}
	tail := text[at+len(marker):]
	if end := strings.IndexByte(tail, '/'); end >= 0 {
		tail = tail[:end]
	}
	if v := strings.TrimSpace(tail); v != "" {
		return v
	}
	return defaultVersion
}

// originOf normalises a URL or bare host into scheme://host:port.
func originOf(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("bad origin %q: %w", raw, err)
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = "https"
	}
	host := u.Hostname()
	if host == "" {
		host = strings.SplitN(u.Path, "/", 2)[0]
	}
	if host == "" {
		return "", fmt.Errorf("bad origin %q", raw)
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + host + ":" + port, nil
}

// encodeCO is the co parameter: base64url, unpadded, terminated with a dot.
func encodeCO(origin string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(origin)) + "."
}

func nonce() string {
	n, err := rand.Int(rand.Reader, big.NewInt(99_000_000))
	if err != nil {
		return "1234567"
	}
	return strconv.FormatInt(n.Int64()+1_000_000, 10)
}

const cbAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func randomToken() string {
	length := 6 + randInt(7)
	buf := make([]byte, length)
	for i := range buf {
		buf[i] = cbAlphabet[randInt(len(cbAlphabet))]
	}
	return string(buf)
}

func randInt(n int) int {
	if n <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// ---------------------------------------------------------------------------
// protobuf wire encoding (only the two shapes Google accepts here)
// ---------------------------------------------------------------------------

func pVarint(n uint64) []byte {
	out := make([]byte, 0, 10)
	for {
		chunk := n & 0x7F
		n >>= 7
		if n != 0 {
			chunk |= 0x80
		}
		out = append(out, byte(chunk))
		if n == 0 {
			return out
		}
	}
}

func pField(num int, value string) []byte {
	out := pVarint(uint64(num<<3) | 2)
	out = append(out, pVarint(uint64(len(value)))...)
	return append(out, value...)
}

func pVarintField(num int, value uint64) []byte {
	out := pVarint(uint64(num << 3))
	return append(out, pVarint(value)...)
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

func round2(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1e6
}
