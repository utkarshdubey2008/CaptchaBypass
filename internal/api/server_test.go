package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"captchabypass/internal/config"
	"captchabypass/internal/envelope"
	"captchabypass/internal/proxy"
	"captchabypass/internal/registry"
)

type stub struct{}

func (stub) Name() string    { return "stub" }
func (stub) Modes() []string { return []string{"stub", "stub_alias"} }

func (stub) Solve(_ context.Context, req registry.Request) *envelope.Envelope {
	if req.SiteKey == "stage" {
		return envelope.Staged("stub", "wants a challenge", map[string]any{"challenge_required": true})
	}
	e := envelope.Solved("stub", "token-"+req.SiteKey)
	e.Method = "stub-method"
	return e
}

func newServer(t *testing.T) *Server {
	t.Helper()
	registry.Register(stub{})
	return New(config.Config{Keys: []string{"k"}}, proxy.New(), "test")
}

func do(t *testing.T, s *Server, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not JSON (%d): %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestLivenessIsPublic(t *testing.T) {
	s := newServer(t)
	rec := do(t, s, http.MethodGet, "/healthz", "", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := decode(t, rec)["ok"]; got != true {
		t.Fatalf("ok = %v", got)
	}
}

func TestHealthRequiresKey(t *testing.T) {
	s := newServer(t)
	if rec := do(t, s, http.MethodGet, "/health", "", nil); rec.Code != 401 {
		t.Fatalf("anonymous /health = %d, want 401", rec.Code)
	}
	rec := do(t, s, http.MethodGet, "/health", "", map[string]string{"X-Api-Key": "k"})
	if rec.Code != 200 {
		t.Fatalf("authorised /health = %d", rec.Code)
	}
	if got := decode(t, rec)["status"]; got != "operational" {
		t.Fatalf("status = %v", got)
	}
}

func TestSolveDispatchesByRouteTail(t *testing.T) {
	s := newServer(t)
	rec := do(t, s, http.MethodGet, "/solve/stub?sitekey=abc", "",
		map[string]string{"X-Api-Key": "k"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	body := decode(t, rec)
	if body["token"] != "token-abc" {
		t.Fatalf("token = %v", body["token"])
	}
	if body["status"] != "completed" {
		t.Fatalf("generic route should report completed, got %v", body["status"])
	}
}

func TestPassRouteReportsSolvedAndFlag(t *testing.T) {
	s := newServer(t)
	rec := do(t, s, http.MethodGet, "/solve/stub/pass?sitekey=abc", "",
		map[string]string{"X-Api-Key": "k"})
	body := decode(t, rec)
	if body["status"] != "solved" {
		t.Fatalf("pass route status = %v", body["status"])
	}
	if body["challenge_required"] != false {
		t.Fatalf("challenge_required = %v", body["challenge_required"])
	}
}

func TestStagedStays200(t *testing.T) {
	s := newServer(t)
	rec := do(t, s, http.MethodGet, "/solve/stub/pass?sitekey=stage", "",
		map[string]string{"X-Api-Key": "k"})
	if rec.Code != 200 {
		t.Fatalf("staged status = %d, want 200", rec.Code)
	}
	body := decode(t, rec)
	if body["status"] != "challenge_required" {
		t.Fatalf("status = %v", body["status"])
	}
	if body["challenge_required"] != true {
		t.Fatalf("challenge_required = %v", body["challenge_required"])
	}
}

func TestTypeAliasResolves(t *testing.T) {
	s := newServer(t)
	rec := do(t, s, http.MethodGet, "/solve?type=stub_alias&sitekey=xy", "",
		map[string]string{"X-Api-Key": "k"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	if got := decode(t, rec)["token"]; got != "token-xy" {
		t.Fatalf("token = %v", got)
	}
}

func TestUnknownTypeIs404(t *testing.T) {
	s := newServer(t)
	rec := do(t, s, http.MethodGet, "/solve?type=nope", "",
		map[string]string{"X-Api-Key": "k"})
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
