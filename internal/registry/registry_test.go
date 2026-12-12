package registry

import (
	"context"
	"testing"

	"captchabypass/internal/envelope"
)

type fake struct{ name string }

func (f fake) Name() string    { return f.name }
func (f fake) Modes() []string { return []string{f.name + "_v2", "Upper Case"} }
func (fake) Solve(context.Context, Request) *envelope.Envelope {
	return envelope.Solved("fake", "tok")
}

// TestRegisterAndLookup covers the canonical name, the declared modes and the
// case/space normalisation routes go through.
func TestRegisterAndLookup(t *testing.T) {
	Register(fake{name: "fake"})
	for _, spelling := range []string{"fake", "FAKE", " Fake ", "fake_v2", "upper_case"} {
		s, ok := Lookup(spelling)
		if !ok {
			t.Errorf("Lookup(%q) missed", spelling)
			continue
		}
		if s.Name() != "fake" {
			t.Errorf("Lookup(%q) = %q", spelling, s.Name())
		}
	}
	if _, ok := Lookup("nothing-here"); ok {
		t.Error("Lookup resolved an unregistered name")
	}
}

// TestAlias points a new spelling at an existing solver.
func TestAlias(t *testing.T) {
	Register(fake{name: "aliased"})
	AliasFamily("aliased", "al", "the-aliased")
	for _, spelling := range []string{"al", "the-aliased"} {
		if s, ok := Lookup(spelling); !ok || s.Name() != "aliased" {
			t.Errorf("Lookup(%q) = %v, %v", spelling, s, ok)
		}
	}
}

// TestNamesIsSorted keeps /health output stable between boots.
func TestNamesIsSorted(t *testing.T) {
	Register(fake{name: "zzz"})
	Register(fake{name: "aaa"})
	names := Names()
	for i := 1; i < len(names); i++ {
		if names[i-1] > names[i] {
			t.Fatalf("Names not sorted: %v", names)
		}
	}
}

// TestRequestGetToleratesNil keeps solvers from panicking on absent extras.
func TestRequestGetToleratesNil(t *testing.T) {
	if got := (Request{}).Get("action"); got != "" {
		t.Fatalf("Get = %q", got)
	}
	if got := (Request{Extra: map[string]string{"a": "b"}}).Get("a"); got != "b" {
		t.Fatalf("Get = %q", got)
	}
}
