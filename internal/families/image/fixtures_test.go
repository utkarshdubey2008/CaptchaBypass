package image

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureDir is the on-demand sample cache filled by scripts/fetch-fixtures.sh.
// The path is relative to this package, three levels below the repo root.
func fixtureDir() string {
	return filepath.Join("..", "..", "..", "testdata", "external")
}

// TestExternalFixturesDecode runs the decoder over real-world samples.
//
// The samples are another vendor's assets and are not tracked, so the test
// skips on a clean checkout. When the cache exists it is the only place the
// decode path meets JPEG at odd dimensions and paletted PNGs, which is exactly
// where a hand-rolled reader breaks first.
func TestExternalFixturesDecode(t *testing.T) {
	dir := fixtureDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("no fixture cache at %s (run scripts/fetch-fixtures.sh)", dir)
	}

	seen := 0
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".part") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("%s: %v", entry.Name(), err)
		}
		img, err := decode(raw)
		if err != nil {
			t.Fatalf("%s: decode: %v", entry.Name(), err)
		}
		bounds := img.Bounds()
		if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
			t.Fatalf("%s: empty bounds %v", entry.Name(), bounds)
		}
		seen++
	}

	if seen == 0 {
		t.Skipf("fixture cache at %s is empty", dir)
	}
	t.Logf("decoded %d external fixtures", seen)
}
