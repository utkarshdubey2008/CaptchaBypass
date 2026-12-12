package api

// Engine tooling routes: deobfuscate, prepare, first-payload, capture, and the
// artifact directory they write to. These expose what the native engine already
// does, so an operator can inspect a challenge without writing Rust.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"captchabypass/internal/engine"
	"captchabypass/internal/registry"
)

// param reads one field from the normalised request.
func param(req registry.Request, name string) string {
	if req.Extra == nil {
		return ""
	}
	return strings.TrimSpace(req.Extra[name])
}

// paramList reads a repeated field, accepting a JSON array from a POST body.
func paramList(req registry.Request, name string) []string {
	raw := param(req, name)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") {
		var list []string
		if err := json.Unmarshal([]byte(raw), &list); err == nil {
			return list
		}
		var anyList []any
		if err := json.Unmarshal([]byte(raw), &anyList); err == nil {
			out := make([]string, 0, len(anyList))
			for _, v := range anyList {
				if s, ok := v.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
	}
	return []string{raw}
}

// artifactDir resolves the directory these routes write to, creating it once.
func (s *Server) artifactDir() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.artifactPath != "" {
		return s.artifactPath, nil
	}
	dir := strings.TrimSpace(os.Getenv("CFBYPASS_ARTIFACTS"))
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "captchabypass-artifacts-")
		if err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	s.artifactPath = dir
	return dir, nil
}

// rootOf returns the artifact root used when a path is already inside it.
func rootOf(fallback string) string {
	if dir := strings.TrimSpace(os.Getenv("CFBYPASS_ARTIFACTS")); dir != "" {
		return dir
	}
	return filepath.Dir(fallback)
}

// captureBinary resolves the capture proxy that ships beside the engine.
func captureBinary() string {
	if p := strings.TrimSpace(os.Getenv("CFSOLVE_CAPTURE_BIN")); p != "" {
		return p
	}
	if eng := engine.Path(); eng != "" {
		sibling := filepath.Join(filepath.Dir(eng), "capture-proxy")
		if st, err := os.Stat(sibling); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return sibling
		}
	}
	if p, err := exec.LookPath("capture-proxy"); err == nil {
		return p
	}
	return ""
}

// artifactName returns a fresh path inside root.
func artifactName(root, prefix, ext string) string {
	return filepath.Join(root, fmt.Sprintf("%s-%d%s", prefix, time.Now().UnixNano(), ext))
}

// engineReply turns one engine result into the response body.
func engineReply(res engine.Result) map[string]any {
	body := map[string]any{
		"ok":      res.OK,
		"type":    res.Type,
		"mode":    res.Mode,
		"elapsed": float64(res.ElapsedMS) / 1000,
	}
	if res.Out != "" {
		body["out"] = res.Out
	}
	if len(res.Artifacts) > 0 {
		body["artifacts"] = res.Artifacts
	}
	if res.BytesIn != 0 {
		body["bytes_in"] = res.BytesIn
		body["bytes_out"] = res.BytesOut
	}
	if res.Error != "" {
		body["error"] = res.Error
	}
	return body
}

// deobfuscate decodes a challenge script supplied as `code` or as a path in
// `file`, and writes the readable program into the artifact directory.
func (s *Server) deobfuscate(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	req, err := s.buildRequest(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	source := param(req, "code")
	if source == "" {
		path := param(req, "file")
		if path == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "status": "failed",
				"error": "code or file is required"})
			return
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
			return
		}
		source = string(raw)
	}

	root, err := s.artifactDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	in := artifactName(root, "input", ".js")
	if err := os.WriteFile(in, []byte(source), 0o600); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	out := artifactName(root, "deobfuscated", ".js")

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.Timeout)*time.Second)
	defer cancel()
	res, err := engine.Solve(ctx, engine.Args{Mode: engine.ModeDeobfuscate, HTML: in, Out: out})
	if err != nil {
		writeJSON(w, 502, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	body := engineReply(res)
	body["artifact"] = artifactURL(res.Out, root)
	code := 200
	if !res.OK {
		code = 502
	}
	writeJSON(w, code, body)
}

// prepare builds the widget encoder and payload map without sending anything.
func (s *Server) prepare(w http.ResponseWriter, r *http.Request) {
	s.engineTask(w, r, engine.ModePrepare)
}

// firstPayload sends only the widget's first payload, for analysis.
func (s *Server) firstPayload(w http.ResponseWriter, r *http.Request) {
	s.engineTask(w, r, engine.ModeFirstPayload)
}

// engineTask runs one engine mode against the request's target URL.
func (s *Server) engineTask(w http.ResponseWriter, r *http.Request, mode engine.Mode) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	req, err := s.buildRequest(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	target := req.URL
	if target == "" {
		target = param(req, "iframe")
	}
	if target == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "status": "failed", "error": "url is required"})
		return
	}
	root, err := s.artifactDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	out := filepath.Join(root, fmt.Sprintf("%s-%d", mode, time.Now().UnixNano()))
	args := engine.Args{
		Mode:    mode,
		URL:     target,
		SiteKey: req.SiteKey,
		Action:  req.Action,
		CData:   param(req, "cdata"),
		Proxy:   req.Proxy,
		Out:     out,
		HTML:    param(req, "html"),
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.Timeout)*time.Second)
	defer cancel()
	res, err := engine.Solve(ctx, args)
	if err != nil {
		writeJSON(w, 502, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	code := 200
	if !res.OK {
		code = 502
	}
	writeJSON(w, code, engineReply(res))
}

// artifactURL maps an absolute path to the /api/artifacts route when it sits
// under the artifact root, and otherwise returns it unchanged.
func artifactURL(path, root string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return path
	}
	return "/api/artifacts/" + filepath.ToSlash(rel)
}

// artifacts serves the files these routes and the async tasks write.
func (s *Server) artifacts(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	root, err := s.artifactDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/api/artifacts/")
	clean := filepath.Clean("/" + rel)
	target := filepath.Join(root, clean)
	if !strings.HasPrefix(target, root+string(os.PathSeparator)) && target != root {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "path escapes the artifact root"})
		return
	}
	st, err := os.Stat(target)
	if err != nil || st.IsDir() {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "artifact not found"})
		return
	}
	if strings.HasSuffix(target, ".json") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeFile(w, r, target)
}

// captureStart launches the MITM proxy that records a browser session so a new
// profile can be built from it.
func (s *Server) captureStart(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	req, err := s.buildRequest(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	bin := captureBinary()
	if bin == "" {
		writeJSON(w, 501, map[string]any{"ok": false, "status": "failed",
			"error": "capture-proxy not found: run `make rust` or set CFSOLVE_CAPTURE_BIN"})
		return
	}

	// Resolve the artifact directory before taking the state lock: artifactDir
	// takes the same lock.
	root, err := s.artifactDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	s.mu.Lock()
	if s.capture != nil && s.capture.proc != nil && s.capture.proc.Process != nil {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"ok": false, "error": "capture already running"})
		return
	}
	port := 8888
	if raw := param(req, "port"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < 65536 {
			port = n
		}
	}
	out := param(req, "out")
	if out == "" {
		out = filepath.Join(root, fmt.Sprintf("capture-%d", time.Now().UnixNano()))
	}
	args := []string{
		"--fingerprint", engine.ProfilePath(),
		"--listen", fmt.Sprintf("0.0.0.0:%d", port),
		"--out", out,
		"--ca-dir", filepath.Join(out, "proxy-ca"),
	}
	for _, site := range paramList(req, "site") {
		args = append(args, "--site", site)
	}
	for _, host := range paramList(req, "mitm_host") {
		args = append(args, "--mitm-host", host)
	}
	if proxy := param(req, "proxy"); proxy != "" {
		args = append(args, "--upstream-proxy", proxy)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		s.mu.Unlock()
		writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	logFile, err := os.Create(filepath.Join(out, "capture.log"))
	if err != nil {
		s.mu.Unlock()
		writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		s.mu.Unlock()
		writeJSON(w, 502, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.capture = &captureState{proc: cmd, out: out, port: port, started: time.Now()}
	s.mu.Unlock()

	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"status": "started",
		"out":    out,
		"port":   port,
		"ca_url": fmt.Sprintf("http://127.0.0.1:%d/ssl", port),
	})
}

// captureStop terminates the proxy and lists what it wrote.
func (s *Server) captureStop(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	s.mu.Lock()
	state := s.capture
	s.capture = nil
	s.mu.Unlock()
	if state == nil || state.proc == nil || state.proc.Process == nil {
		writeJSON(w, 409, map[string]any{"ok": false, "error": "capture not running"})
		return
	}
	_ = state.proc.Process.Signal(os.Interrupt)
	done := make(chan error, 1)
	go func() { done <- state.proc.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = state.proc.Process.Kill()
		<-done
	}

	sessions := []string{}
	if entries, err := os.ReadDir(filepath.Join(state.out, "sessions")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				sessions = append(sessions, e.Name())
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"status":   "stopped",
		"out":      state.out,
		"port":     state.port,
		"uptime":   time.Since(state.started).Round(time.Second).String(),
		"sessions": sessions,
		"traffic":  artifactURL(filepath.Join(state.out, "traffic.json"), rootOf(state.out)),
	})
}
