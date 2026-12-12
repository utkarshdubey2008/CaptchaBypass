package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config describes one browser process.
type Config struct {
	// Chrome is the executable. Empty means search the usual locations.
	Chrome string
	// Headless defaults to true.
	Headless bool
	// Timeout bounds launch and connect.
	Timeout time.Duration
	// Proxy is an optional http:// or socks5:// URL passed to the browser.
	Proxy string
	// UserAgent overrides the browser UA. Empty derives one from the build.
	UserAgent string
	// Locale defaults to en-US.
	Locale string
	// Log receives launch diagnostics; nil discards them.
	Log func(format string, args ...any)
}

// Browser is a running Chromium plus its page connection.
type Browser struct {
	cmd     *exec.Cmd
	dir     string
	port    int
	client  *Client
	http    *http.Client
	pageID  string
	version string
	ua      string

	closeOnce sync.Once
}

// ErrNoChrome is returned when no Chromium binary can be found.
var ErrNoChrome = errors.New("chromium not found: install chromium or set CFSOLVE_CHROME")

// ChromePath resolves the browser binary.
func ChromePath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("CFSOLVE_CHROME")); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	// Playwright's managed build, if the box has one.
	home, _ := os.UserHomeDir()
	if home != "" {
		matches, _ := filepath.Glob(filepath.Join(home, ".cache", "ms-playwright", "chromium-*", "chrome-linux*", "chrome"))
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && !st.IsDir() {
				return m, nil
			}
		}
	}
	return "", ErrNoChrome
}

// Available reports whether a browser can be launched.
func Available() bool {
	_, err := ChromePath()
	return err == nil
}

// Launch starts Chromium with a temporary profile and connects to its page.
func Launch(ctx context.Context, cfg Config) (*Browser, error) {
	bin, err := ChromePath()
	if err != nil {
		return nil, err
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.Locale == "" {
		cfg.Locale = "en-US"
	}
	logf := cfg.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}

	dir, err := os.MkdirTemp("", "cbp-browser-")
	if err != nil {
		return nil, err
	}

	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + dir,
		"--no-sandbox",
		"--disable-blink-features=AutomationControlled",
		"--disable-features=IsolateOrigins,site-per-process,Translate,BackForwardCache",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-background-timer-throttling",
		"--disable-renderer-backgrounding",
		"--disable-dev-shm-usage",
		"--disable-popup-blocking",
		"--metrics-recording-only",
		"--password-store=basic",
		"--use-mock-keychain",
		"--window-size=1280,900",
		"--lang=" + cfg.Locale,
		// hCaptcha renders its challenge into WebGL. SwiftShader keeps that
		// working on hosts without a GPU.
		"--use-gl=angle",
		"--use-angle=swiftshader",
		"--enable-unsafe-swiftshader",
		"--ignore-gpu-blocklist",
	}
	if cfg.Headless {
		args = append(args, "--headless=new")
	}
	if cfg.Proxy != "" {
		args = append(args, "--proxy-server="+cfg.Proxy)
	}
	args = append(args, "about:blank")

	cmd := exec.Command(bin, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("launch chromium: %w", err)
	}

	b := &Browser{cmd: cmd, dir: dir, http: &http.Client{Timeout: 10 * time.Second}}
	deadline := time.Now().Add(cfg.Timeout)
	portFile := filepath.Join(dir, "DevToolsActivePort")
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(portFile)
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) >= 2 {
				port, perr := strconv.Atoi(strings.TrimSpace(lines[0]))
				if perr == nil && port > 0 {
					b.port = port
					break
				}
			}
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			b.Close()
			return nil, fmt.Errorf("chromium exited during launch")
		}
		time.Sleep(80 * time.Millisecond)
	}
	if b.port == 0 {
		b.Close()
		return nil, fmt.Errorf("chromium did not open a devtools port within %s", cfg.Timeout)
	}

	// The page target already exists because a URL was passed on the command
	// line; connecting to it directly keeps every command page-scoped.
	target, err := b.firstPage(ctx)
	if err != nil {
		b.Close()
		return nil, err
	}
	b.pageID = target.ID
	b.version = target.Browser
	b.ua = cfg.UserAgent
	if b.ua == "" {
		b.ua = defaultUA(target.Browser, cfg.Locale)
	}

	client, err := Dial(ctx, target.WebSocketDebuggerURL)
	if err != nil {
		b.Close()
		return nil, err
	}
	b.client = client
	logf("chromium %s on port %d, page %s", target.Browser, b.port, target.ID)
	return b, nil
}

type targetInfo struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	Browser              string `json:"Browser"`
}

func (b *Browser) firstPage(ctx context.Context) (targetInfo, error) {
	var list []targetInfo
	url := fmt.Sprintf("http://127.0.0.1:%d/json/list", b.port)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := b.http.Do(req)
	if err != nil {
		return targetInfo{}, fmt.Errorf("devtools list: %w", err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return targetInfo{}, fmt.Errorf("devtools list: %w", err)
	}
	for _, t := range list {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			return t, nil
		}
	}
	return targetInfo{}, errors.New("no page target in browser")
}

var chromeVersionRe = regexp.MustCompile(`Chrome/([0-9.]+)`)

// defaultUA turns the browser's own version string into a desktop UA so the
// "HeadlessChrome" token never reaches the page.
func defaultUA(browserVersion, locale string) string {
	major := "139"
	full := "139.0.0.0"
	if m := chromeVersionRe.FindStringSubmatch(browserVersion); len(m) == 2 {
		parts := strings.Split(m[1], ".")
		major = parts[0]
		full = m[1]
	}
	_ = full
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + major + ".0.0.0 Safari/537.36"
}

// Client exposes the page-scoped DevTools client.
func (b *Browser) Client() *Client { return b.client }

// Port is the devtools port.
func (b *Browser) Port() int { return b.port }

// UserAgent is the UA the browser reports.
func (b *Browser) UserAgent() string { return b.ua }

// Close kills the browser and removes the profile.
func (b *Browser) Close() {
	b.closeOnce.Do(func() {
		if b.client != nil {
			b.client.Close()
		}
		if b.cmd != nil && b.cmd.Process != nil {
			_ = b.cmd.Process.Kill()
			_, _ = b.cmd.Process.Wait()
		}
		if b.dir != "" {
			os.RemoveAll(b.dir)
		}
	})
}
