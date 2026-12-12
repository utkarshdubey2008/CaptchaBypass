package httpx

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Response is the small view of an HTTP reply the solvers need.
type Response struct {
	Status int
	Body   []byte
	Header http.Header
}

// Text returns the body as a string.
func (r *Response) Text() string { return string(r.Body) }

// Header1 returns one header value, case-insensitively, or "".
func (r *Response) Header1(name string) string {
	if r == nil || r.Header == nil {
		return ""
	}
	return r.Header.Get(name)
}

// Get performs a GET with per-request headers.
func (c *Client) Get(ctx context.Context, rawURL string, headers map[string]string) (*Response, error) {
	return c.do(ctx, http.MethodGet, rawURL, nil, headers)
}

// PostForm performs a form-encoded POST.
func (c *Client) PostForm(ctx context.Context, rawURL string, form url.Values, headers map[string]string) (*Response, error) {
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range headers {
		h[k] = v
	}
	return c.do(ctx, http.MethodPost, rawURL, []byte(form.Encode()), h)
}

// PostRaw performs a POST with an exact body and caller-supplied content type.
func (c *Client) PostRaw(ctx context.Context, rawURL string, body []byte, headers map[string]string) (*Response, error) {
	return c.do(ctx, http.MethodPost, rawURL, body, headers)
}

func (c *Client) do(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) (*Response, error) {
	var rdr io.Reader
	if body != nil {
		rdr = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return &Response{Status: resp.StatusCode, Body: raw, Header: resp.Header.Clone()}, nil
}

// ---------------------------------------------------------------------------
// Session cache
//
// A solve is a short burst of requests to the same host. Rebuilding the
// transport per call pays a TCP + TLS handshake every time, which on a
// proxy exit is 80-250 ms of pure overhead. The cache keeps the transport
// (and therefore its idle connections) while handing each solve a fresh
// cookie jar, so no state leaks between callers.
// ---------------------------------------------------------------------------

var (
	poolMu   sync.Mutex
	pool     = map[string]*http.Transport{}
	poolKeys []string
)

const maxTransports = 24

// Borrow returns a client bound to the proxy and user agent, sharing a cached
// transport but with an empty cookie jar.
func Borrow(proxyURL, userAgent string) (*Client, error) {
	base, err := transport(proxyURL, userAgent)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	return &Client{HTTP: &http.Client{Transport: base, Jar: jar, Timeout: 120 * time.Second},
		Proxy: proxyURL, UserAgent: userAgent}, nil
}

// Discard drops a cached transport after a hard failure so the next call
// starts from a clean connection pool.
func Discard(proxyURL, userAgent string) {
	key := proxyURL + "\x00" + userAgent
	poolMu.Lock()
	defer poolMu.Unlock()
	if t, ok := pool[key]; ok {
		t.CloseIdleConnections()
		delete(pool, key)
		for i, k := range poolKeys {
			if k == key {
				poolKeys = append(poolKeys[:i], poolKeys[i+1:]...)
				break
			}
		}
	}
}

// Len reports how many transports are cached.
func Len() int {
	poolMu.Lock()
	defer poolMu.Unlock()
	return len(pool)
}

func transport(proxyURL, userAgent string) (*http.Transport, error) {
	key := proxyURL + "\x00" + userAgent
	poolMu.Lock()
	if t, ok := pool[key]; ok {
		poolMu.Unlock()
		return t, nil
	}
	poolMu.Unlock()

	c, err := New(proxyURL)
	if err != nil {
		return nil, err
	}
	t, ok := c.HTTP.Transport.(*http.Transport)
	if !ok {
		return nil, errNoTransport
	}
	poolMu.Lock()
	if len(poolKeys) >= maxTransports {
		oldest := poolKeys[0]
		if old, present := pool[oldest]; present {
			old.CloseIdleConnections()
			delete(pool, oldest)
		}
		poolKeys = poolKeys[1:]
	}
	pool[key] = t
	poolKeys = append(poolKeys, key)
	poolMu.Unlock()
	return t, nil
}
