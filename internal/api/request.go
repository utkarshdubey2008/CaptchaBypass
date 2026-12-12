package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"captchabypass/internal/envelope"
	"captchabypass/internal/families/hcaptcha"
	"captchabypass/internal/registry"
)

// buildRequest normalises a GET query or a POST body into one Request.
//
// The flat map keeps every parameter so a family can read a provider-specific
// field without this layer knowing about it.
func (s *Server) buildRequest(r *http.Request) (registry.Request, error) {
	flat, err := s.flatParams(r)
	if err != nil {
		return registry.Request{}, err
	}

	typ := first(flat, "type", "mode", "family", "captcha_type")
	if typ == "" {
		typ = routeTail(r.URL.Path)
	}

	req := registry.Request{
		Type:    strings.ToLower(strings.TrimSpace(typ)),
		URL:     first(flat, "url", "page", "target", "pageurl", "page_url", "websiteurl", "website_url"),
		SiteKey: first(flat, "sitekey", "site_key", "siteKey", "websitekey", "site_key_value"),
		Host:    first(flat, "host", "domain", "pagehost"),
		Action:  first(flat, "action"),
		Proxy:   s.exitFor(flat),
		Timeout: timeoutOf(flat),
		Extra:   flat,
	}
	if req.Type == "" {
		req.Type = "auto"
	}
	return req, nil
}

// flatParams merges the JSON body (POST) and the query string (both methods)
// into one string map. Query values win, which matches what callers expect and
// keeps a browser URL able to override a stale body field.
func (s *Server) flatParams(r *http.Request) (map[string]string, error) {
	flat := map[string]string{}
	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if readErr != nil {
			return nil, readErr
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			var body map[string]any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&body); err != nil {
				return nil, errNoBody
			}
			for k, v := range body {
				flat[k] = stringify(v)
			}
			// Some families take the whole document as their input (ALTCHA
			// accepts the challenge object unwrapped), so keep the raw body.
			flat["_body"] = string(raw)
		}
	}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			flat[k] = v[len(v)-1]
		}
	}
	return flat, nil
}

// routeTail turns /solve/altcha/pass into "altcha".
func routeTail(path string) string {
	path = strings.TrimSuffix(path, "/")
	if path == "" || path == "/solve" || path == "/api/solve" {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		switch parts[i] {
		case "", "solve", "api", "pass", "info":
			continue
		}
		return parts[i]
	}
	return ""
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	case []any, map[string]any:
		buf, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		return string(buf)
	default:
		return fmt.Sprint(t)
	}
}

// hcaptchaInfoSolve is a thin shim so the route stays readable.
func hcaptchaInfoSolve(ctx context.Context, host, sitekey, exit, ua, rqdata string, timeout int) *envelope.Envelope {
	return hcaptcha.Info(ctx, host, sitekey, exit, ua, rqdata, timeout)
}

func randomID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(buf)
}
