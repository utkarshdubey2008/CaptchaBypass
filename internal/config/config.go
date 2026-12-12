// Package config reads service settings from the environment once.
package config

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Config is the process-wide configuration.
type Config struct {
	Keys      []string // API keys; empty means auth off
	Workers   int      // Friendly Captcha block workers; 0 means auto
	PoolFile  string   // optional server-side proxy pool file
	Addr      string
	DocsPath  string // optional override for the embedded API reference
	UserAgent string
}

// Load builds a Config from environment variables.
//
// CFBYPASS_KEY and CFBYPASS_KEYS are both honoured so a single-secret deploy
// and a multi-tenant deploy use the same binary.
func Load() Config {
	keys := keys("CFBYPASS_KEYS")
	if single := strings.TrimSpace(os.Getenv("CFBYPASS_KEY")); single != "" {
		keys = append([]string{single}, keys...)
	}
	return Config{
		Keys:      dedupe(keys),
		Workers:   intEnv("FC_WORKERS", 0),
		PoolFile:  env("CFSOLVE_POOL", "pool.txt"),
		Addr:      env("ADDR", "0.0.0.0:8077"),
		DocsPath:  strings.TrimSpace(os.Getenv("CFBYPASS_DOCS")),
		UserAgent: strings.TrimSpace(os.Getenv("CFBYPASS_UA")),
	}
}

// AutoWorkers is the default block-worker count for CPU-bound families.
func (c Config) AutoWorkers() int {
	if c.Workers > 0 {
		return c.Workers
	}
	n := runtime.NumCPU()
	if n > 8 {
		n = 8
	}
	if n < 1 {
		n = 1
	}
	return n
}

// Authorised reports whether the presented key is accepted.
func (c Config) Authorised(presented string) bool {
	if len(c.Keys) == 0 {
		return true
	}
	for _, k := range c.Keys {
		if presented != "" && presented == k {
			return true
		}
	}
	return false
}

func env(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func intEnv(name string, def int) int {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func keys(name string) []string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil
	}
	return keysFrom(raw)
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// keysFrom is the parser behind keys(), kept separate so it is testable
// without touching the process environment.
func keysFrom(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t'
	}) {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
