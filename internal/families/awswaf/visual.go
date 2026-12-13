package awswaf

import (
	"context"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/registry"
)

// VisualChallenge is the material a visual (captcha) interstitial carries.
//
// The visual branch is the same state as the silent one — the values come out
// of the same window.gokuProps blob — but they travel differently. AWS WAF
// splits them into three separate parameters on the captcha exchange, which is
// also the shape every hosted reader expects:
//
//	key      the AWS WAF public key, the long AQIDAH… blob
//	iv       the per-page initialisation vector
//	context  the per-page opaque context
//
// Script holds the captcha.js URL when the page names one and Base the sibling
// folder the visual endpoints live beside. Both are empty on pages that only
// ship the challenge script.
type VisualChallenge struct {
	Key     string
	IV      string
	Context string
	Script  string
	Base    string
}

// ParseVisual pulls the visual material out of an interstitial page.
//
// It shares the gokuProps reader with the silent branch on purpose: AWS WAF
// has shipped both shapes from the same blob, so a second parser would be a
// second place to get the brace matching wrong.
func ParseVisual(html string) VisualChallenge {
	found := ParseInterstitial(html)
	out := VisualChallenge{
		Key:     found.Goku["key"],
		IV:      found.Goku["iv"],
		Context: found.Goku["context"],
	}
	if script, ok := found.Scripts["captcha"]; ok {
		out.Script = script
		out.Base = TokenBase(script)
	} else {
		out.Base = found.TokenHost
	}
	return out
}

// Complete reports whether all three request parameters are present.
func (v VisualChallenge) Complete() bool {
	return v.Key != "" && v.IV != "" && v.Context != ""
}

// Missing lists the parameters still absent, in request order.
func (v VisualChallenge) Missing() []string {
	var out []string
	if v.Key == "" {
		out = append(out, "key")
	}
	if v.IV == "" {
		out = append(out, "iv")
	}
	if v.Context == "" {
		out = append(out, "context")
	}
	return out
}

// Detail renders the material for an envelope. The key is reported in full so
// a caller can forward it to a reader backend, plus its length so a truncated
// scrape is obvious at a glance.
func (v VisualChallenge) Detail() map[string]any {
	out := map[string]any{
		"key":     v.Key,
		"key_len": len(v.Key),
		"iv":      v.IV,
		"context": v.Context,
	}
	if v.Base != "" {
		out["token_base"] = v.Base
	}
	if v.Script != "" {
		out["captcha_script"] = v.Script
	}
	if gaps := v.Missing(); len(gaps) > 0 {
		out["missing"] = gaps
	}
	return out
}

// visualMode reports whether the caller asked for the visual branch.
func visualMode(req registry.Request) bool {
	switch strings.ToLower(strings.TrimSpace(req.Get("mode"))) {
	case "visual", "captcha", "image":
		return true
	}
	return false
}

// solveVisual answers a request that names the visual branch explicitly.
//
// It never invents a token: the visual branch ends in a puzzle answer, so the
// contract is to hand back the three parameters plus the page they came from
// and let the caller supply the reading. A complete hand-off is staged; a page
// without all three parameters is a hard failure that names the gaps.
func solveVisual(ctx context.Context, req registry.Request, page, ua string, start time.Time) *envelope.Envelope {
	if page == "" {
		return envelope.Failed("awswaf", "the visual branch needs url or domain to fetch the interstitial").Done(start)
	}
	status, html, headers, err := FetchPage(ctx, page, req.Proxy, ua, req.Timeout)
	if err != nil {
		return envelope.Failed("awswaf", err.Error()).Done(start)
	}

	visual := ParseVisual(html)
	detail := map[string]any{
		"page_status": status,
		"waf_action":  headers[actionHeader],
		"page":        page,
	}
	for k, v := range visual.Detail() {
		detail[k] = v
	}

	if !visual.Complete() {
		e := envelope.Failed("awswaf", "the page carries no complete visual captcha state")
		e.Detail = mergeDetail(detail, map[string]any{
			"head": truncate(html, 200),
			"hint": "the page is not behind the AWS WAF visual interstitial, or it ships the state to a browser only",
		})
		return e.Done(start)
	}

	e := envelope.Staged("awswaf", "visual captcha needs a text answer", detail)
	e.Put("mode", "visual")
	return e.Done(start)
}
