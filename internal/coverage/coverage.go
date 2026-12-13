// Package coverage tracks which challenge families this service answers and
// which are still open, so "did we cover everything" is a table rather than a
// memory exercise.
//
// The list is deliberately wider than the code: it carries the families a
// commercial solver surface advertises, because that is the surface callers
// migrate from. A family only reads "done" when a solver in this repository
// answers it end to end.
package coverage

import "sort"

// Status is how far a family has come.
type Status string

const (
	// Done means the family is answered end to end by a solver here.
	Done Status = "done"
	// Partial means some branch works and another is open; Note says which.
	Partial Status = "partial"
	// Missing means the family is known and not implemented.
	Missing Status = "not-started"
	// OutOfScope means the family needs a reader we do not ship, and the
	// route is expected to stay open rather than be faked.
	OutOfScope Status = "out-of-scope"
)

// Entry is one row of the coverage table.
type Entry struct {
	// Family is the canonical name, the spelling used in a request's type.
	Family string
	// Spellings lists the accepted aliases, empty when the name is unique.
	Spellings []string
	// Package is the solver package, empty when nothing implements it.
	Package string
	// Status is the row's state.
	Status Status
	// Note records the open branch or the reason a row stops where it does.
	Note string
}

// table is the single source of truth. Keep it sorted by canonical family.
var table = []Entry{
	{Family: "alibaba", Status: Missing, Note: "slider with a signed trail; no wire yet"},
	{Family: "altcha", Spellings: []string{"altcha-pow", "altcha_pow"}, Package: "internal/families/altcha", Status: Done, Note: "both versions: digest scan, and the PBKDF2 prefix scan"},
	{Family: "atb_captcha", Status: Missing},
	{Family: "audio", Status: Missing, Note: "clip transcription; needs a speech reader"},
	{Family: "awswaf", Spellings: []string{"awswaf_token", "aws_waf", "aws", "waf", "aws-waf", "amazonwaf", "amazon_waf", "aws_waf_captcha", "awswaf_challenge"}, Package: "internal/families/awswaf", Status: Partial, Note: "silent challenge to token is done; the visual branch hands off key/iv/context and needs a reading"},
	{Family: "basilisk", Status: Missing},
	{Family: "binance", Status: Missing, Note: "slider over a signed image pair"},
	{Family: "canvas", Status: Missing, Note: "glyph reading on a canvas frame"},
	{Family: "captchafox", Status: Missing},
	{Family: "capy", Spellings: []string{"capy_puzzle"}, Status: Missing},
	{Family: "clearance", Spellings: []string{"cf_clearance", "cloudflare", "iuam", "cloudflare_clearance"}, Package: "internal/families/clearance", Status: Done},
	{Family: "coordinates", Status: Missing, Note: "click-a-point over a target image"},
	{Family: "cutcaptcha", Status: Missing},
	{Family: "cybersiara", Status: Missing},
	{Family: "datadome", Status: Missing},
	{Family: "drag_and_drop", Status: Missing, Note: "piece-to-slot placement over a background image"},
	{Family: "friendlycaptcha", Spellings: []string{"friendly", "frc", "friendly_captcha"}, Package: "internal/families/friendly", Status: Done},
	{Family: "funcaptcha", Spellings: []string{"arkose", "arkose_labs"}, Status: Missing},
	{Family: "geetest", Spellings: []string{"geetest_v3"}, Status: Missing},
	{Family: "geetest_v4", Status: Missing},
	{Family: "grid", Status: Missing, Note: "tile selection over a 3x3 to 5x5 board"},
	{Family: "hcaptcha", Spellings: []string{"h-captcha", "hcaptcha-enterprise", "hcaptcha_enterprise"}, Package: "internal/families/hcaptcha", Status: Done},
	{Family: "hunt", Status: Missing},
	{Family: "image", Spellings: []string{"captcha", "ocr", "image_captcha"}, Package: "internal/families/image", Status: Done, Note: "glyph reading through the local engine, five preprocessing variants"},
	{Family: "imperva", Status: Missing},
	{Family: "keycaptcha", Status: Missing, Note: "assembled key puzzle"},
	{Family: "lemin", Status: Missing},
	{Family: "mtcaptcha", Spellings: []string{"mt_captcha"}, Package: "internal/families/mtcaptcha", Status: Partial, Note: "wire and fold proof are exact; the 4-7 character text gate is open"},
	{Family: "prosopo", Status: Missing},
	{Family: "recaptcha", Spellings: []string{"recaptcha2", "recaptcha3", "recaptcha-enterprise", "enterprise_recaptcha", "recaptcha_v2", "recaptcha_v3", "recaptcha_invisible", "recaptcha_enterprise"}, Package: "internal/families/recaptcha", Status: Done},
	{Family: "rotate", Spellings: []string{"rotate_many"}, Status: Missing, Note: "angle recovery per image"},
	{Family: "shapes", Spellings: []string{"owncaptcha", "coloured_shapes", "shape_math"}, Package: "internal/families/owncaptcha", Status: Done, Note: "contour features into a linear classifier, no image model"},
	{Family: "temu", Status: Missing},
	{Family: "tencent", Status: Missing},
	{Family: "text", Status: Missing, Note: "question answering; needs a language model"},
	{Family: "tspd", Status: Missing},
	{Family: "turnstile", Spellings: []string{"cf_turnstile", "cloudflare_turnstile", "turnstile_token"}, Package: "internal/families/turnstile", Status: Done},
	{Family: "vk_captcha", Spellings: []string{"vk_image"}, Status: Missing},
	{Family: "yandex", Spellings: []string{"smartcaptcha", "yandex_smart_captcha", "yandex-smartcaptcha", "yandex_smartcaptcha"}, Package: "internal/families/yandex", Status: Done},
	{Family: "yidun", Status: Missing},
}

// All returns the table in family order.
func All() []Entry {
	out := make([]Entry, len(table))
	copy(out, table)
	sort.Slice(out, func(i, j int) bool { return out[i].Family < out[j].Family })
	return out
}

// Lookup finds a row by canonical name.
func Lookup(family string) (Entry, bool) {
	for _, e := range table {
		if e.Family == family {
			return e, true
		}
	}
	return Entry{}, false
}

// ByStatus groups the table by state, preserving family order inside a group.
func ByStatus() map[Status][]Entry {
	out := map[Status][]Entry{}
	for _, e := range All() {
		out[e.Status] = append(out[e.Status], e)
	}
	return out
}

// Counts reports how many rows sit in each state.
func Counts() map[Status]int {
	out := map[Status]int{}
	for _, e := range table {
		out[e.Status]++
	}
	return out
}

// Implemented lists the families a solver here answers at least partially.
func Implemented() []Entry {
	var out []Entry
	for _, e := range All() {
		if e.Status == Done || e.Status == Partial {
			out = append(out, e)
		}
	}
	return out
}
