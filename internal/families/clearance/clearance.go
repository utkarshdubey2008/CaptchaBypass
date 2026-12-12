// Package clearance obtains a Cloudflare cf_clearance cookie for a challenge page.
//
// The page serves a script that fingerprints the connection, answers an
// interstitial, and sets the cookie only when the answer matches. The engine in
// rust/cfsolve executes that script against a captured profile; this package
// hands it the URL and reports the cookie jar it came back with.
package clearance

import (
	"context"
	"strings"
	"time"

	"captchabypass/internal/engine"
	"captchabypass/internal/envelope"
	"captchabypass/internal/registry"
)

// StatusNotChallenged reports that the origin served the page directly. It is
// neither a failure nor a credential: the caller needed nothing.
// isUnchallenged recognises the engine's "nothing to clear" result.
func isUnchallenged(reason string) bool {
	low := strings.ToLower(reason)
	return strings.Contains(low, "without a challenge") || strings.Contains(low, "no challenge")
}

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "clearance" }

// Modes lists every type spelling this solver answers.
func (Solver) Modes() []string {
	return []string{"clearance", "cf_clearance", "cloudflare", "iuam", "cloudflare_clearance"}
}

// Solve clears one page.
func (s Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	timeout := time.Duration(max(req.Timeout, 240)) * time.Second

	args := engine.Args{
		Mode:    engine.ModeClearance,
		URL:     req.URL,
		Proxy:   req.Proxy,
		Timeout: timeout,
	}
	if html := req.Get("html"); html != "" {
		args.Mode = engine.ModeClearanceHTML
		args.HTML = html
	}
	if strings.Contains(strings.ToLower(req.Get("mode")), "html") && args.HTML == "" {
		args.HTML = req.Get("page_html")
		args.Mode = engine.ModeClearanceHTML
	}
	if args.URL == "" {
		e := envelope.Failed("clearance", "pass url of the challenge page")
		return e.Done(start)
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := engine.Solve(cctx, args)
	e := envelope.Failed("clearance", "")
	switch {
	case err != nil:
		e.Error = err.Error()
	case res.Clearance != "":
		e = &envelope.Envelope{OK: true, Solved: true, Status: envelope.StatusSolved, Type: "clearance"}
		e.Method = "native-interstitial"
		e.Cookies = res.Jar()
		e.Put("cf_clearance", res.Clearance).
			Put("http", res.HTTP).
			Put("page_url", res.PageURL).
			Put("html_bytes", res.HTMLBytes).
			Put("cookie_count", len(res.Cookies))
		if res.UserAgent != "" {
			e.UserAgent = res.UserAgent
		}
	default:
		reason := res.Error
		if reason == "" {
			reason = "the page did not set cf_clearance"
		}
		if isUnchallenged(reason) {
			// The origin served the page directly, so no cookie is needed. That
			// is a successful probe, not a failed solve, and reporting it as
			// challenge_required would make a caller look for a browser it does
			// not need.
			e = &envelope.Envelope{OK: true, Solved: false, Status: envelope.StatusNotChallenged, Type: "clearance"}
			e.Put("http", res.HTTP).
				Put("page_url", res.PageURL).
				Put("html_bytes", res.HTMLBytes).
				Put("note", "the origin answered without a challenge; no cookie is required")
			break
		}
		if strings.Contains(strings.ToLower(reason), "challenge") {
			e = envelope.Staged("clearance", reason, map[string]any{
				"challenge_required": true,
				"http":               res.HTTP,
			})
		} else {
			e = envelope.Failed("clearance", reason)
		}
	}
	e.Proxy = registry.RedactProxy(req.Proxy)
	return e.Done(start)
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
