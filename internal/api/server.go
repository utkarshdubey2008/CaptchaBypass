// Package api is the HTTP surface: one listener, one JSON envelope, every
// family behind the same authentication and the same proxy parameter.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"captchabypass/internal/config"
	"captchabypass/internal/engine"
	"captchabypass/internal/envelope"
	"captchabypass/internal/families/image"
	"captchabypass/internal/proxy"
	"captchabypass/internal/registry"
)

// Server holds the process-wide wiring.
type Server struct {
	cfg     config.Config
	pool    *proxy.Pool
	version string
	started time.Time

	mu           sync.Mutex
	tasks        map[string]*task
	artifactPath string
	capture      *captureState
}

// captureState is the one MITM proxy session the process allows at a time.
type captureState struct {
	proc    *exec.Cmd
	out     string
	port    int
	started time.Time
}

type task struct {
	status   string
	created  time.Time
	finished time.Time
	code     int
	result   *envelope.Envelope
}

// New builds the server around a configured pool.
func New(cfg config.Config, pool *proxy.Pool, version string) *Server {
	return &Server{
		cfg:     cfg,
		pool:    pool,
		version: version,
		started: time.Now(),
		tasks:   map[string]*task{},
	}
}

// Handler returns the mux with middleware applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", s.liveness)
	mux.HandleFunc("/livez", s.liveness)
	mux.HandleFunc("/", s.root)
	mux.HandleFunc("/docs", s.docs)
	mux.HandleFunc("/docs/", s.docs)
	mux.HandleFunc("/api/docs", s.docs)
	mux.HandleFunc("/docs.html", s.docs)
	mux.HandleFunc("/stats", s.stats)
	mux.HandleFunc("/api/stats", s.stats)
	mux.HandleFunc("/health", s.health)
	mux.HandleFunc("/api/status", s.health)
	mux.HandleFunc("/hcaptcha/info", s.hcaptchaInfo)
	mux.HandleFunc("/solve/hcaptcha/info", s.hcaptchaInfo)
	mux.HandleFunc("/hcaptcha/pass", s.hcaptchaPass)
	mux.HandleFunc("/solve/hcaptcha/pass", s.hcaptchaPass)
	mux.HandleFunc("/recaptcha/pass", s.recaptchaPass)
	mux.HandleFunc("/solve/recaptcha/pass", s.recaptchaPass)
	mux.HandleFunc("/deobfuscate", s.deobfuscate)
	mux.HandleFunc("/prepare", s.prepare)
	mux.HandleFunc("/solve/prepare", s.prepare)
	mux.HandleFunc("/first-payload", s.firstPayload)
	mux.HandleFunc("/solve/first-payload", s.firstPayload)
	mux.HandleFunc("/capture/start", s.captureStart)
	mux.HandleFunc("/capture/stop", s.captureStop)
	mux.HandleFunc("/api/artifacts/", s.artifacts)
	mux.HandleFunc("/api/task", s.taskCreate)
	mux.HandleFunc("/api/task/", s.taskPoll)
	mux.HandleFunc("/solve", s.solve)
	mux.HandleFunc("/api/solve", s.solve)
	mux.HandleFunc("/solve/", s.solve)

	return s.middleware(mux)
}

// middleware adds CORS, keeps the connection reusable and logs one line per
// request in the shape every client already parses.
func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "content-type, x-api-key, authorization")
		w.Header().Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		started := time.Now()
		rec := &recorder{ResponseWriter: w, code: 200}
		next.ServeHTTP(rec, r)
		log.Printf("%s %s %d %s", r.Method, r.URL.RequestURI(), rec.code,
			time.Since(started).Round(time.Microsecond))
	})
}

type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

// ---------------------------------------------------------------------------
// Public routes
// ---------------------------------------------------------------------------

func (s *Server) liveness(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/" || r.URL.Path == "/index.html":
		writeHTML(w, 200, indexHTML)
	case passRoutes[r.URL.Path] != "":
		// The short spellings (/altcha/pass, /waf/pass, …) share the normal
		// solve handler; the mux only needs to know they exist.
		s.solve(w, r)
	default:
		s.notFound(w)
	}
}

func (s *Server) docs(w http.ResponseWriter, _ *http.Request) {
	writeHTML(w, 200, s.docsHTML())
}

func (s *Server) notFound(w http.ResponseWriter) {
	writeJSON(w, 404, map[string]any{"error": "not found"})
}

// ---------------------------------------------------------------------------
// Introspection
// ---------------------------------------------------------------------------

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	writeJSON(w, 200, map[string]any{
		"status":            "operational",
		"version":           s.version,
		"engine":            "browserless-http",
		"families":          registry.Names(),
		"spellings":         registry.Spellings(),
		"modes":             registry.Names(),
		"user_agent":        s.userAgent(),
		"proxy_pool":        s.pool.Len(),
		"auth_required":     len(s.cfg.Keys) > 0,
		"api_keys":          len(s.cfg.Keys),
		"workers":           s.cfg.AutoWorkers(),
		"tasks":             s.taskCount(),
		"uptime_seconds":    int(time.Since(s.started).Seconds()),
		"connection_groups": connectionGroups(),
		"native_engine":     enginePath(),
		"ocr_available":     image.Available(),
	})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	writeJSON(w, 200, cgroupStats())
}

// ---------------------------------------------------------------------------
// Solve routes
// ---------------------------------------------------------------------------

// passRoutes is the short spelling of every direct-exchange family, exactly as
// the published API. One payload shape works for all of them.
var passRoutes = map[string]string{
	"/altcha/pass":                    "altcha",
	"/solve/altcha/pass":              "altcha",
	"/friendlycaptcha/pass":           "friendlycaptcha",
	"/solve/friendlycaptcha/pass":     "friendlycaptcha",
	"/frc/pass":                       "friendlycaptcha",
	"/solve/frc/pass":                 "friendlycaptcha",
	"/yandex/pass":                    "yandex",
	"/solve/yandex/pass":              "yandex",
	"/yandex-smartcaptcha/pass":       "yandex",
	"/solve/yandex-smartcaptcha/pass": "yandex",
	"/mtcaptcha/pass":                 "mtcaptcha",
	"/solve/mtcaptcha/pass":           "mtcaptcha",
	"/awswaf/pass":                    "awswaf",
	"/solve/awswaf/pass":              "awswaf",
	"/aws-waf/pass":                   "awswaf",
	"/solve/aws-waf/pass":             "awswaf",
	"/waf/pass":                       "awswaf",
	"/solve/waf/pass":                 "awswaf",
	"/turnstile/pass":                 "turnstile",
	"/solve/turnstile/pass":           "turnstile",
	"/cf-turnstile/pass":              "turnstile",
	"/solve/cf-turnstile/pass":        "turnstile",
	"/clearance/pass":                 "clearance",
	"/solve/clearance/pass":           "clearance",
	"/cf-clearance/pass":              "clearance",
	"/solve/cf-clearance/pass":        "clearance",
	"/cf/pass":                        "clearance",
	"/solve/cf/pass":                  "clearance",
	"/captcha/pass":                   "image",
	"/solve/captcha/pass":             "image",
	"/captcha":                        "image",
	"/solve/captcha":                  "image",
	"/image/pass":                     "image",
	"/solve/image/pass":               "image",
	"/image":                          "image",
	"/ocr":                            "image",
	"/shapes":                         "shapes",
	"/solve/shapes":                   "shapes",
	"/owncaptcha":                     "shapes",
	"/solve/owncaptcha":               "shapes",
	"/shape/ocr":                      "shapes",
	"/turnstile":                      "turnstile",
	"/solve/turnstile":                "turnstile",
	"/clearance":                      "clearance",
	"/solve/clearance":                "clearance",
}

func (s *Server) solve(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	req, err := s.buildRequest(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}

	// A /pass route and the generic route differ only in the status word they
	// report, so the family code stays in one place. Every path that ends in
	// /pass is one, whether it came from the short table or the long spelling.
	if typ, ok := passRoutes[r.URL.Path]; ok {
		req.Type = typ
	}
	if strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/pass") {
		s.dispatch(w, r, req, true)
		return
	}

	if req.Type == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "status": "failed",
			"error": "type is required", "known": registry.Spellings()})
		return
	}
	s.dispatch(w, r, req, false)
}

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request, req registry.Request, pass bool) {
	solver, ok := registry.Lookup(req.Type)
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "status": "failed",
			"error": "unknown type " + strconv.Quote(req.Type), "known": registry.Spellings()})
		return
	}
	start := time.Now()
	timeout := time.Duration(maxInt(req.Timeout, 30)) * time.Second
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	env := solver.Solve(ctx, req).Done(start)
	if req.Proxy != "" {
		env.Proxy = registry.RedactProxy(req.Proxy)
	}
	if pass {
		env.Put("challenge_required", env.Status == envelope.StatusStaged)
	} else if env.Solved {
		env.Status = "completed"
	}
	writeJSON(w, env.HTTPStatus(), env)
}

func (s *Server) recaptchaPass(w http.ResponseWriter, r *http.Request) {
	s.pass(w, r, "recaptcha")
}

func (s *Server) hcaptchaPass(w http.ResponseWriter, r *http.Request) {
	s.pass(w, r, "hcaptcha")
}

func (s *Server) hcaptchaInfo(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	flat, err := s.flatParams(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	sitekey := first(flat, "sitekey", "site_key")
	host := first(flat, "host", "domain")
	if sitekey == "" || host == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "sitekey and host are required"})
		return
	}
	exit := s.exitFor(flat)
	env := hcaptchaInfoSolve(r.Context(), host, sitekey, exit, flat["user_agent"], flat["rqdata"], timeoutOf(flat))
	writeJSON(w, env.HTTPStatus(), env)
}

func (s *Server) pass(w http.ResponseWriter, r *http.Request, typ string) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	req, err := s.buildRequest(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "status": "failed", "error": err.Error()})
		return
	}
	req.Type = typ
	s.dispatch(w, r, req, true)
}

// ---------------------------------------------------------------------------
// Async task table
// ---------------------------------------------------------------------------

func (s *Server) taskCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	req, err := s.buildRequest(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"status": "failed", "error": err.Error()})
		return
	}
	flat, _ := s.flatParams(r)
	id := randomID()
	t := &task{status: envelope.StatusRunning, created: time.Now()}
	s.mu.Lock()
	s.tasks[id] = t
	s.mu.Unlock()

	run := func() {
		start := time.Now()
		var env *envelope.Envelope
		if solver, ok := registry.Lookup(req.Type); ok {
			timeout := time.Duration(maxInt(req.Timeout, 120)) * time.Second
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			env = solver.Solve(ctx, req).Done(start)
		} else {
			env = envelope.Failed(req.Type, "unknown type "+strconv.Quote(req.Type))
		}
		if req.Proxy != "" {
			env.Proxy = registry.RedactProxy(req.Proxy)
		}
		status := "failed"
		if env.Solved {
			status = "done"
		}
		s.mu.Lock()
		t.status = status
		t.code = env.HTTPStatus()
		t.result = env
		t.finished = time.Now()
		s.mu.Unlock()
	}

	if truthy(flat["async"]) {
		go run()
		writeJSON(w, 202, map[string]any{"status": envelope.StatusRunning, "id": id,
			"poll": "/api/task/" + id})
		return
	}
	run()
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, t.code, map[string]any{"status": t.status, "id": id, "result": t.result})
}

func (s *Server) taskPoll(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		unauthorised(w)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/task/")
	if id == "" {
		s.notFound(w)
		return
	}
	s.mu.Lock()
	t, ok := s.tasks[id]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, 404, map[string]any{"status": "failed", "error": "unknown task"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.status == envelope.StatusRunning {
		writeJSON(w, 200, map[string]any{"status": envelope.StatusRunning, "id": id,
			"elapsed": roundSeconds(time.Since(t.created))})
		return
	}
	writeJSON(w, t.code, map[string]any{"status": t.status, "id": id, "result": t.result})
}

func (s *Server) taskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tasks)
}

// pruneTasks drops finished tasks older than an hour so the map cannot grow
// without bound on a long-lived instance.
func (s *Server) pruneTasks() {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-time.Hour)
	for id, t := range s.tasks {
		if !t.finished.IsZero() && t.finished.Before(cutoff) {
			delete(s.tasks, id)
		}
	}
}

// Janitor runs the task sweep on a ticker until ctx is cancelled. It is
// separate from New so a test that builds a Server does not leak the
// goroutine, and separate from Handler so the lifetime is the process's.
func (s *Server) Janitor(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.pruneTasks()
		}
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func (s *Server) authorised(r *http.Request) bool {
	given := r.Header.Get("X-Api-Key")
	if given == "" {
		given = r.Header.Get("Wuwa-Api-Key")
	}
	if given == "" {
		given = r.Header.Get("Api-Key")
	}
	if given == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			given = strings.TrimPrefix(auth, "Bearer ")
		}
	}
	if given == "" {
		q := r.URL.Query()
		given = q.Get("key")
		if given == "" {
			given = q.Get("api_key")
		}
	}
	return s.cfg.Authorised(given)
}

func (s *Server) userAgent() string {
	if s.cfg.UserAgent != "" {
		return s.cfg.UserAgent
	}
	return defaultUserAgent
}

func (s *Server) exitFor(flat map[string]string) string {
	raw := first(flat, "proxy", "proxies", "proxy_url")
	if raw == "" {
		return s.pool.Next()
	}
	if parsed := proxy.Parse([]string{raw}); len(parsed) > 0 {
		return parsed[0]
	}
	return ""
}

func unauthorised(w http.ResponseWriter) {
	writeJSON(w, 401, map[string]any{"error": "Unauthorized"})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	buf, err := json.Marshal(body)
	if err != nil {
		code = 500
		buf = []byte(`{"ok":false,"error":"encode failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(buf)))
	w.WriteHeader(code)
	_, _ = w.Write(buf)
}

func writeHTML(w http.ResponseWriter, code int, html string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(html)))
	w.WriteHeader(code)
	_, _ = w.Write([]byte(html))
}

func first(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != "" {
			return v
		}
	}
	return ""
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func timeoutOf(flat map[string]string) int {
	if v := flat["timeout"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 120
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func roundSeconds(d time.Duration) float64 {
	return float64(d.Milliseconds()) / 1000
}

var errNoBody = errors.New("body must be a JSON object")

// enginePath reports where the native Cloudflare solver was found, or an empty
// string when it is absent — the same value /health and the docs quote.
func enginePath() string {
	return engine.Path()
}
