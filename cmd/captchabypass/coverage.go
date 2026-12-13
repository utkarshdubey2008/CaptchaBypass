package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"captchabypass/internal/coverage"
)

// printCoverage writes the family table to stdout, one row per known family.
//
// The table is wider than the service on purpose: it carries the families a
// caller migrating from a hosted solver expects to find, marked with what is
// actually here. Rows are grouped by state so the open work reads first.
func printCoverage() {
	order := []coverage.Status{coverage.Done, coverage.Partial, coverage.Missing, coverage.OutOfScope}
	grouped := coverage.ByStatus()

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "FAMILY\tSTATUS\tPACKAGE\tNOTE")
	for _, status := range order {
		for _, e := range grouped[status] {
			pkg := e.Package
			if pkg == "" {
				pkg = "-"
			}
			note := e.Note
			if note == "" {
				note = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Family, e.Status, pkg, note)
		}
	}
	w.Flush()

	counts := coverage.Counts()
	fmt.Fprintf(os.Stdout, "\n%d families: %d done, %d partial, %d not-started, %d out-of-scope\n",
		len(coverage.All()), counts[coverage.Done], counts[coverage.Partial],
		counts[coverage.Missing], counts[coverage.OutOfScope])
}
