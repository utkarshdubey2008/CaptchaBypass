// Package registry maps every route spelling and type alias onto a solver.
package registry

import (
	"context"
	"sort"
	"strings"

	"captchabypass/internal/envelope"
	"captchabypass/internal/proxy"
)

// Request is the normalised input every solver receives.
type Request struct {
	Type    string
	URL     string
	SiteKey string
	Host    string
	Action  string
	Proxy   string
	Timeout int
	Extra   map[string]string
}

// Get returns an extra field, tolerating a nil map.
func (r Request) Get(key string) string {
	if r.Extra == nil {
		return ""
	}
	return r.Extra[key]
}

// Solver is one challenge family.
type Solver interface {
	Name() string
	Solve(ctx context.Context, req Request) *envelope.Envelope
}

// Modes is implemented by a solver that answers several type spellings.
type Modes interface {
	Modes() []string
}

var (
	solvers = map[string]Solver{}
	aliases = map[string]string{}
	ordered []string
)

// Register adds a solver under its canonical name and every mode it declares.
func Register(s Solver) {
	name := normalise(s.Name())
	solvers[name] = s
	aliases[name] = name
	ordered = append(ordered, name)
	if m, ok := s.(Modes); ok {
		for _, spelling := range m.Modes() {
			aliases[normalise(spelling)] = name
		}
	}
	sort.Strings(ordered)
}

// Alias points a type name at an existing solver.
func Alias(alias, canonical string) {
	aliases[normalise(alias)] = normalise(canonical)
}

// AliasFamily lets a package declare its spellings in one call.
func AliasFamily(canonical string, spellings ...string) {
	for _, s := range spellings {
		Alias(s, canonical)
	}
}

// Lookup resolves a type or route tail to its solver.
func Lookup(name string) (Solver, bool) {
	if canonical, ok := aliases[normalise(name)]; ok {
		s, ok := solvers[canonical]
		return s, ok
	}
	return nil, false
}

// Names lists every registered canonical family.
func Names() []string { return append([]string(nil), ordered...) }

// Spellings lists every accepted type name, aliases included.
func Spellings() []string {
	out := make([]string, 0, len(aliases))
	for a := range aliases {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// RedactProxy strips credentials so a response body is safe to paste in a
// ticket or a log.
func RedactProxy(raw string) string { return proxy.Redacted(raw) }

func normalise(name string) string {
	t := strings.ToLower(strings.TrimSpace(name))
	t = strings.ReplaceAll(t, " ", "_")
	return t
}
