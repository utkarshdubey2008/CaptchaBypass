// Package engine runs the native Cloudflare solver.
//
// Turnstile and clearance are not HTTP exchanges a Go program can write from
// scratch: the challenge is a JavaScript VM the provider rebuilds constantly.
// The Rust engine (rust/cfsolve, vendored) deobfuscates the program, executes it
// against a captured browser profile and returns the widget token or the
// cleared page. This package is the seam: locate the binary, hand it one task,
// read the single JSON object it prints.
package engine

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The engine resolves its answer tables relative to the profile path, so the
// whole directory ships inside the binary and is materialised next to the
// profile at first use.
var (
	//go:embed assets/safari-26-ios.json
	fingerprint []byte
	//go:embed assets/safari-26-ios/answers.json
	answers []byte
	//go:embed assets/safari-26-ios/challenge-page-answers.json
	challengeAnswers []byte
)

// Mode is a task the engine understands.
type Mode string

const (
	// ModeAuto solves a Turnstile widget or clears a challenge page, whichever
	// the URL serves.
	ModeAuto Mode = "auto"
	// ModeTurnstile renders a widget for a sitekey and returns its token.
	ModeTurnstile Mode = "turnstile"
	// ModeClearance clears a challenge page and returns cf_clearance plus the
	// whole cookie jar.
	ModeClearance Mode = "clearance"
	// ModeClearanceHTML clears a challenge page the caller already fetched.
	ModeClearanceHTML Mode = "clearance-html"
	// ModeDeobfuscate decodes a challenge script from a local file.
	ModeDeobfuscate Mode = "deobfuscate"
	// ModePrepare builds the widget encoder and payload field map without
	// sending anything, for inspection.
	ModePrepare Mode = "prepare"
	// ModeFirstPayload sends only the widget's first payload.
	ModeFirstPayload Mode = "first-payload"
)

// Args is one task.
type Args struct {
	Mode    Mode
	URL     string
	SiteKey string
	Action  string
	CData   string
	HTML    string
	Proxy   string
	Out     string
	Timeout time.Duration
}

// Result is the decoded JSON object the engine printed.
type Result struct {
	OK        bool       `json:"ok"`
	Type      string     `json:"type"`
	Token     string     `json:"token"`
	Clearance string     `json:"cf_clearance"`
	HTTP      int        `json:"http"`
	PageURL   string     `json:"page_url"`
	HTMLBytes int        `json:"html_bytes"`
	Error     string     `json:"error"`
	Mode      string     `json:"mode"`
	UserAgent string     `json:"user_agent"`
	ElapsedMS float64    `json:"elapsed_ms"`
	Out       string     `json:"out"`
	BytesIn   int        `json:"bytes_in"`
	BytesOut  int        `json:"bytes_out"`
	Artifacts []Artifact `json:"artifacts"`
	Cookies   []Cookie   `json:"cookies"`
}

// Artifact is one file the engine wrote to the --out directory.
type Artifact struct {
	Name  string `json:"name"`
	Bytes int    `json:"bytes"`
}

// ProfilePath returns the profile file the engine and the capture proxy read.
func ProfilePath() string {
	p, err := fingerprintPath()
	if err != nil {
		return ""
	}
	return p
}

// Cookie is one entry of the cleared jar.
type Cookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Jar flattens the cookie list into the map the envelope reports.
func (r Result) Jar() map[string]string {
	if len(r.Cookies) == 0 {
		return nil
	}
	out := make(map[string]string, len(r.Cookies))
	for _, c := range r.Cookies {
		out[c.Name] = c.Value
	}
	return out
}

var (
	pathOnce   sync.Once
	binaryPath string
	binaryErr  error
	profileMux sync.Mutex
	profileAt  string
)

// Path reports where the engine binary was found, for /health.
func Path() string {
	pathOnce.Do(func() {
		binaryPath, binaryErr = locate()
	})
	return binaryPath
}

// locate resolves the binary from the environment, the checkout, the container
// layout, then PATH — in that order, so every supported deployment works with
// no configuration.
func locate() (string, error) {
	if p := strings.TrimSpace(os.Getenv("CFSOLVE_BIN")); p != "" {
		if isExecutable(p) {
			return p, nil
		}
		return "", fmt.Errorf("CFSOLVE_BIN=%s is not executable", p)
	}
	var candidates []string
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		candidates = append(candidates,
			filepath.Join(dir, "cfbypass"),
			filepath.Join(dir, "..", "rust", "cfsolve", "target", "release", "cfbypass"),
		)
	}
	candidates = append(candidates,
		filepath.Join("rust", "cfsolve", "target", "release", "cfbypass"),
		"/opt/cfbypass/cfbypass",
	)
	for _, c := range candidates {
		if isExecutable(c) {
			return c, nil
		}
	}
	if p, err := exec.LookPath("cfbypass"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("cfbypass binary not found: run `make rust` or set CFSOLVE_BIN")
}

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// fingerprintPath materialises the embedded profile once per process and
// returns its path. The engine reads it as a file, not a string.
func fingerprintPath() (string, error) {
	profileMux.Lock()
	defer profileMux.Unlock()
	if profileAt != "" {
		return profileAt, nil
	}
	if p := strings.TrimSpace(os.Getenv("CFSOLVE_PROFILE")); p != "" {
		profileAt = p
		return p, nil
	}
	dir, err := os.MkdirTemp("", "cfsolve-profile-")
	if err != nil {
		return "", fmt.Errorf("profile dir: %w", err)
	}
	files := map[string][]byte{
		filepath.Join(dir, "safari-26-ios.json"):                           fingerprint,
		filepath.Join(dir, "safari-26-ios", "answers.json"):                answers,
		filepath.Join(dir, "safari-26-ios", "challenge-page-answers.json"): challengeAnswers,
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", fmt.Errorf("profile dir: %w", err)
		}
		if err := os.WriteFile(path, body, 0o600); err != nil {
			return "", fmt.Errorf("profile write: %w", err)
		}
	}
	profileAt = filepath.Join(dir, "safari-26-ios.json")
	return profileAt, nil
}

// Solve runs one task and returns the decoded reply.
//
// The engine prints progress on stderr and one JSON object on the last line of
// stdout, so the parser scans backwards for the final object rather than
// assuming a single line of output.
func Solve(ctx context.Context, args Args) (Result, error) {
	var out Result
	bin := Path()
	if binaryPath == "" {
		return out, binaryErr
	}
	profile, err := fingerprintPath()
	if err != nil {
		return out, err
	}

	cmd := exec.CommandContext(ctx, bin, "--mode", string(args.Mode), "--fingerprint", profile)
	add := func(flag, value string) {
		if value != "" {
			cmd.Args = append(cmd.Args, flag, value)
		}
	}
	if args.URL != "" {
		cmd.Args = append(cmd.Args, "--url", args.URL)
	}
	add("--sitekey", args.SiteKey)
	add("--action", args.Action)
	add("--cdata", args.CData)
	add("--html", args.HTML)
	add("--proxy", args.Proxy)
	add("--out", args.Out)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()

	line, found := lastJSONObject(stdout.Bytes())
	if !found {
		reason := strings.TrimSpace(stderr.String())
		if reason == "" {
			reason = "engine produced no output"
		}
		if err != nil {
			return out, fmt.Errorf("%s: %s", strings.TrimSpace(err.Error()), lastLine(reason))
		}
		return out, fmt.Errorf("%s", lastLine(reason))
	}
	if jerr := json.Unmarshal(line, &out); jerr != nil {
		return out, fmt.Errorf("bad engine output: %w", jerr)
	}
	if !out.OK && out.Error == "" {
		out.Error = lastLine(stderr.String())
	}
	return out, nil
}

// lastJSONObject returns the last line that starts with '{' and parses.
func lastJSONObject(raw []byte) ([]byte, bool) {
	var best []byte
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if !json.Valid(line) {
			continue
		}
		best = append(best[:0], line...)
	}
	return best, len(best) > 0
}

// lastLine returns the final non-empty line, which is where the engine puts the
// reason a solve failed.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}
