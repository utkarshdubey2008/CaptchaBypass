package api

import (
	_ "embed"
	"os"

	"captchabypass/internal/httpx"
)

// The two pages are compiled into the binary so a single artifact is enough to
// run and to read the reference. CFBYPASS_DOCS still overrides the reference
// with a file on disk for a live edit during development.
//
//go:embed assets/index.html
var indexHTML string

//go:embed assets/docs.html
var embeddedDocs string

const defaultUserAgent = httpx.DefaultUA

func (s *Server) docsHTML() string {
	if s.cfg.DocsPath != "" {
		if raw, err := os.ReadFile(s.cfg.DocsPath); err == nil {
			return string(raw)
		}
	}
	return embeddedDocs
}
