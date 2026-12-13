package coverage

import (
	"sort"
	"strings"
	"testing"
)

func TestTableIsSortedAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i, e := range table {
		if e.Family == "" {
			t.Fatalf("row %d has no family", i)
		}
		if seen[e.Family] {
			t.Fatalf("duplicate family %q", e.Family)
		}
		seen[e.Family] = true
		if i > 0 && table[i-1].Family >= e.Family {
			t.Fatalf("table not sorted at %q", e.Family)
		}
	}
}

func TestStatusesAreKnown(t *testing.T) {
	valid := map[Status]bool{Done: true, Partial: true, Missing: true, OutOfScope: true}
	for _, e := range table {
		if !valid[e.Status] {
			t.Fatalf("%s has unknown status %q", e.Family, e.Status)
		}
	}
}

func TestImplementedRowsNameAPackage(t *testing.T) {
	for _, e := range Implemented() {
		if e.Package == "" {
			t.Fatalf("%s is %s but names no package", e.Family, e.Status)
		}
	}
}

func TestMissingRowsNameNoPackage(t *testing.T) {
	for _, e := range table {
		if e.Status == Missing && e.Package != "" {
			t.Fatalf("%s is not-started but claims %q", e.Family, e.Package)
		}
	}
}

func TestPartialRowsExplainTheOpenBranch(t *testing.T) {
	for _, e := range table {
		if e.Status == Partial && strings.TrimSpace(e.Note) == "" {
			t.Fatalf("%s is partial with no note", e.Family)
		}
	}
}

func TestAllIsACopy(t *testing.T) {
	first := All()
	first[0].Family = "mutated"
	if All()[0].Family == "mutated" {
		t.Fatal("All returned the backing array")
	}
}

func TestLookupAndCounts(t *testing.T) {
	if e, ok := Lookup("turnstile"); !ok || e.Status != Done {
		t.Fatalf("turnstile = %v %v", e, ok)
	}
	if _, ok := Lookup("no-such-family"); ok {
		t.Fatal("lookup invented a row")
	}
	counts := Counts()
	total := 0
	for _, n := range counts {
		total += n
	}
	if total != len(table) {
		t.Fatalf("counts total %d, table %d", total, len(table))
	}
}

func TestByStatusCoversEverything(t *testing.T) {
	grouped := ByStatus()
	var names []string
	for status, rows := range grouped {
		names = append(names, string(status))
		if len(rows) == 0 {
			t.Fatalf("%s group is empty", status)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatal("no groups")
	}
}
