// Package turnstile mints Cloudflare Turnstile tokens through the native engine.
//
// Turnstile is not a two-request handshake. api.js builds a per-page challenge
// program, the widget solves it inside a set of instrumented web APIs, and the
// result is posted to challenges.cloudflare.com. The engine in rust/cfsolve
// deobfuscates that program and runs it against a captured Safari profile, so the
// token is produced without a renderer. This package is the Go face of it: one
// engine invocation, one envelope.
package turnstile

import (
	"context"
	"strings"
	"time"

	"captchabypass/internal/engine"
	"captchabypass/internal/envelope"
	"captchabypass/internal/registry"
)

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "turnstile" }

// Modes lists every type spelling this solver answers.
func (Solver) Modes() []string {
	return []string{"turnstile", "cf_turnstile", "cloudflare_turnstile", "turnstile_token"}
}

// Solve runs one widget.
func (s Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	timeout := time.Duration(max(req.Timeout, 180)) * time.Second

	mode := strings.ToLower(req.Get("mode"))
	args := engine.Args{
		Mode:    engine.ModeTurnstile,
		URL:     req.URL,
		SiteKey: req.SiteKey,
		Action:  req.Action,
		CData:   req.Get("cdata"),
		Proxy:   req.Proxy,
		Timeout: timeout,
	}
	switch mode {
	case "auto", "page", "clearance":
		args.Mode = engine.ModeAuto
	case "html", "turnstile-html":
		args.Mode = engine.ModeTurnstile
		args.HTML = req.Get("html")
	case "prepare", "first-payload", "firstpayload":
		args.Mode = "first-payload"
	}
	if args.URL == "" && args.SiteKey == "" {
		e := envelope.Failed("turnstile", "pass url, or sitekey for a blank-page widget")
		return e.Done(start)
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := engine.Solve(cctx, args)
	e := envelope.Failed("turnstile", "")
	switch {
	case err != nil:
		e.Error = err.Error()
	case res.Token != "":
		e = envelope.Completed("turnstile", res.Token)
		e.Method = "native-widget"
		e.Put("flow", "turnstile")
		e.Put("len", len(res.Token))
		if res.UserAgent != "" {
			e.UserAgent = res.UserAgent
		}
	case res.OK:
		// prepare / first-payload: the artifacts are the answer, not a token.
		e = envelope.Failed("turnstile", "the engine produced no token")
		if res.Type != "" {
			e.Put("engine_type", res.Type)
		}
	default:
		reason := res.Error
		if reason == "" {
			reason = "the widget did not produce a token"
		}
		if isGated(reason) {
			e = envelope.Staged("turnstile", reason, map[string]any{
				"challenge_required": true,
				"mode":               string(args.Mode),
			})
		} else {
			e = envelope.Failed("turnstile", reason)
		}
	}
	e.Proxy = registry.RedactProxy(req.Proxy)
	if res.Mode != "" {
		e.Put("engine_mode", res.Mode)
	}
	return e.Done(start)
}

// isGated recognises the engine's "the widget wants a human" family of errors,
// which are an honest staging rather than a transport fault.
func isGated(reason string) bool {
	low := strings.ToLower(reason)
	for _, needle := range []string{"interactive", "challenge", "captcha", "interstitial", "blocked"} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
