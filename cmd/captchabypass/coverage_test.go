package main

import (
	"testing"

	"captchabypass/internal/coverage"
	"captchabypass/internal/registry"
)

// TestEveryRegisteredFamilyHasACoverageRow keeps the coverage table honest from
// the service side: a solver that registers without a row (or with a row that
// claims it is not implemented) fails the build.
func TestEveryRegisteredFamilyHasACoverageRow(t *testing.T) {
	register()
	for _, name := range registry.Names() {
		row, ok := coverage.Lookup(name)
		if !ok {
			t.Fatalf("family %q is registered but has no coverage row", name)
		}
		if row.Status != coverage.Done && row.Status != coverage.Partial {
			t.Fatalf("family %q is registered but marked %q", name, row.Status)
		}
		if row.Package == "" {
			t.Fatalf("family %q is registered but names no package", name)
		}
	}
}

// TestEveryCoveredFamilyResolves stops the table drifting the other way: a row
// that claims work must resolve through the registry.
func TestEveryCoveredFamilyResolves(t *testing.T) {
	register()
	for _, row := range coverage.Implemented() {
		if _, ok := registry.Lookup(row.Family); !ok {
			t.Fatalf("coverage claims %q is %s but the registry has no solver", row.Family, row.Status)
		}
		for _, spelling := range row.Spellings {
			if _, ok := registry.Lookup(spelling); !ok {
				t.Fatalf("coverage lists spelling %q for %q but the registry does not accept it", spelling, row.Family)
			}
		}
	}
}
