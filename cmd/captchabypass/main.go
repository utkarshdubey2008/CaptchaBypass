// Command captchabypass is the service entry point: one binary, one listener,
// every challenge family behind one JSON envelope.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"captchabypass/internal/api"
	"captchabypass/internal/config"
	"captchabypass/internal/families/altcha"
	"captchabypass/internal/families/awswaf"
	"captchabypass/internal/families/clearance"
	"captchabypass/internal/families/friendly"
	"captchabypass/internal/families/hcaptcha"
	"captchabypass/internal/families/image"
	"captchabypass/internal/families/mtcaptcha"
	"captchabypass/internal/families/owncaptcha"
	"captchabypass/internal/families/recaptcha"
	"captchabypass/internal/families/turnstile"
	"captchabypass/internal/families/yandex"
	"captchabypass/internal/proxy"
	"captchabypass/internal/registry"
)

// version is stamped at build time with -ldflags "-X main.version=…".
var version = "1.0.1"

func main() {
	probe := flag.Bool("healthcheck", false, "probe the local listener and exit")
	showCoverage := flag.Bool("coverage", false, "print the family coverage table and exit")
	flag.Parse()
	if *probe {
		os.Exit(healthcheck())
	}
	if *showCoverage {
		printCoverage()
		return
	}

	cfg := config.Load()
	register()

	pool := proxy.New(loadPool(cfg.PoolFile, os.Getenv("CFBYPASS_POOL"))...)
	server := api.New(cfg, pool, version)

	janitor, stopJanitor := context.WithCancel(context.Background())
	defer stopJanitor()
	go server.Janitor(janitor)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       95 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		log.Printf("captchabypass %s on %s  families=%v auth=%v pool=%d",
			version, cfg.Addr, registry.Names(), len(cfg.Keys) > 0, pool.Len())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	log.Printf("stopped")
}

// register wires every family and the spellings clients already use.
func register() {
	registry.Register(recaptcha.Solver{})
	registry.Register(hcaptcha.Solver{})
	registry.Register(altcha.Solver{})
	registry.Register(friendly.Solver{})
	registry.Register(yandex.Solver{})
	registry.Register(mtcaptcha.Solver{})
	registry.Register(awswaf.Solver{})
	registry.Register(turnstile.Solver{})
	registry.Register(clearance.Solver{})
	registry.Register(image.Solver{})
	registry.Register(owncaptcha.Solver{})

	// Type spellings recovered from the previous API surface and from public
	// integrations, so an existing caller keeps working unchanged.
	aliases := map[string]string{
		"recaptcha2":           "recaptcha",
		"recaptcha3":           "recaptcha",
		"recaptcha-enterprise": "recaptcha",
		"enterprise_recaptcha": "recaptcha",
		"h-captcha":            "hcaptcha",
		"hcaptcha-enterprise":  "hcaptcha",
		"friendly":             "friendlycaptcha",
		"frc":                  "friendlycaptcha",
		"friendly_captcha":     "friendlycaptcha",
		"altcha-pow":           "altcha",
		"altcha_pow":           "altcha",
		"smartcaptcha":         "yandex",
		"yandex_smart_captcha": "yandex",
		"yandex-smartcaptcha":  "yandex",
		"mt_captcha":           "mtcaptcha",
		"aws":                  "awswaf",
		"waf":                  "awswaf",
		"aws-waf":              "awswaf",
		"amazonwaf":            "awswaf",
		"amazon_waf":           "awswaf",
		"aws_waf_captcha":      "awswaf",
		"awswaf_challenge":     "awswaf",
		"cf_turnstile":         "turnstile",
		"cloudflare_turnstile": "turnstile",
		"turnstile_token":      "turnstile",
		"cf_clearance":         "clearance",
		"cloudflare":           "clearance",
		"cloudflare_clearance": "clearance",
		"iuam":                 "clearance",
		"captcha":              "image",
		"ocr":                  "image",
		"image_captcha":        "image",
	}
	for alias, canonical := range aliases {
		registry.Alias(alias, canonical)
	}
}

// healthcheck gives a container runtime a liveness probe that needs neither a
// shell nor curl inside the image. It dials the configured address and asks for
// /healthz, treating any 200 as alive.
func healthcheck() int {
	addr := config.Load().Addr
	if addr == "" {
		addr = "0.0.0.0:8077"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		port = "8077"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// loadPool reads the pool file and the inline environment variable. Comments
// and blank lines are dropped; every remaining entry is handed to proxy.Parse,
// which understands the vendor spellings.
func loadPool(path, inline string) []string {
	var entries []string
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if at := strings.Index(line, " #"); at > 0 {
					line = strings.TrimSpace(line[:at])
				}
				entries = append(entries, line)
			}
		}
	}
	if inline = strings.TrimSpace(inline); inline != "" {
		entries = append(entries, inline)
	}
	return entries
}
