// Package httpx is the shared HTTP client: Chrome-fingerprinted TLS over
// uTLS, with transparent HTTP/SOCKS proxy dialing.
//
// Every browserless exchange goes through here so the provider sees one
// consistent client: Chrome ALPN, Chrome cipher order, Chrome extensions.
// A plain stdlib fallback is used when a proxy scheme uTLS cannot dial
// cleanly (socks4 family).
package httpx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"
)

// DefaultUA is the user agent every exchange presents.
const DefaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"

// Client wraps an http.Client configured for one exit.
type Client struct {
	HTTP      *http.Client
	Proxy     string // raw proxy URL, "" for direct
	UserAgent string
}

var errNoTransport = errors.New("httpx: transport is not an *http.Transport")

// New builds a client for the given proxy URL ("" = direct).
func New(proxyURL string) (*Client, error) {
	t := &http.Transport{
		ForceAttemptHTTP2:   false, // uTLS dialer owns ALPN; h2 via stdlib would renegotiate
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 12 * time.Second,
	}
	c := &Client{HTTP: &http.Client{Transport: t, Timeout: 60 * time.Second},
		Proxy: proxyURL, UserAgent: DefaultUA}
	if proxyURL == "" {
		t.DialTLSContext = dialTLS
		return c, nil
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("proxy url: %w", err)
	}
	switch {
	case u.Scheme == "http" || u.Scheme == "https":
		t.Proxy = http.ProxyURL(u)
		t.DialTLSContext = dialTLS
	case u.Scheme == "socks5" || u.Scheme == "socks5h":
		d, err := socksDialer(u)
		if err != nil {
			return nil, err
		}
		t.DialContext = d.DialContext
		t.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			raw, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return tlsHandshake(ctx, raw, hostOnly(addr))
		}
	default: // socks4/socks4a: stdlib CONNECT-free dialer is not provided
		return nil, errors.New("socks4 proxies are not supported; use socks5 or http")
	}
	return c, nil
}

// dialTLS performs the uTLS Chrome handshake for direct connections.
func dialTLS(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 15 * time.Second}
	raw, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return tlsHandshake(ctx, raw, hostOnly(addr))
}

func tlsHandshake(ctx context.Context, raw net.Conn, host string) (net.Conn, error) {
	cfg := &utls.Config{ServerName: host}
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	spec, err := chromeHello()
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	conn := utls.UClient(raw, cfg, utls.HelloCustom)
	if err := conn.ApplyPreset(spec); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return conn, nil
}

// chromeHello returns Chrome's ClientHello with ALPN pinned to http/1.1.
//
// The preset advertises h2 + http/1.1, but this transport hands a raw TLS
// connection to net/http, which frames HTTP/1.1 only. A server that picked h2
// would answer with a binary preface the transport cannot read, so the ALPN
// list is narrowed. Everything else — cipher order, curves, extensions, GREASE
// values — stays Chrome's, which is what the exit fingerprints.
func chromeHello() (*utls.ClientHelloSpec, error) {
	// A spec is built per connection on purpose. uTLS mutates the extension
	// values it is handed while building the hello, so a shared spec corrupts
	// every handshake after the first. Building it is a struct copy; the
	// network round trip dominates by orders of magnitude.
	spec, err := utls.UTLSIdToSpec(utls.HelloChrome_Auto)
	if err != nil {
		return nil, err
	}
	for i := range spec.Extensions {
		if alpn, ok := spec.Extensions[i].(*utls.ALPNExtension); ok {
			alpn.AlpnProtocols = []string{"http/1.1"}
		}
	}
	return &spec, nil
}

func hostOnly(addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return h
}

func socksDialer(u *url.URL) (*proxiedDialer, error) {
	// Minimal SOCKS5 CONNECT client; avoids a third-party dependency.
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "1080"
	}
	auth := ""
	if u.User != nil {
		pass, _ := u.User.Password()
		auth = u.User.Username() + ":" + pass
	}
	return &proxiedDialer{addr: net.JoinHostPort(host, port), auth: auth}, nil
}

type proxiedDialer struct {
	addr string
	auth string
}

func (d *proxiedDialer) DialContext(ctx context.Context, _, target string) (net.Conn, error) {
	raw, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", d.addr)
	if err != nil {
		return nil, err
	}
	if err := socksConnect(ctx, raw, target, d.auth); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return raw, nil
}

func socksConnect(ctx context.Context, conn net.Conn, target, auth string) error {
	deadline := time.Time{}
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port := 0
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	// greeting: offer no-auth + user/pass when credentials exist
	methods := []byte{0x00}
	if auth != "" {
		methods = append(methods, 0x02)
	}
	if _, err := conn.Write([]byte{0x05, byte(len(methods))}); err != nil {
		return err
	}
	_, _ = conn.Write(methods)
	greet := make([]byte, 2)
	if _, err := readFull(conn, greet); err != nil {
		return err
	}
	if greet[0] != 0x05 {
		return errors.New("socks: bad version")
	}
	switch greet[1] {
	case 0x00:
	case 0x02:
		if auth == "" {
			return errors.New("socks: server demands auth, none given")
		}
		name, pass, _ := strings.Cut(auth, ":")
		req := append([]byte{0x01, byte(len(name))}, name...)
		req = append(req, byte(len(pass)))
		req = append(req, pass...)
		if _, err := conn.Write(req); err != nil {
			return err
		}
		resp := make([]byte, 2)
		if _, err := readFull(conn, resp); err != nil {
			return err
		}
		if resp[1] != 0x00 {
			return errors.New("socks: auth rejected")
		}
	default:
		return errors.New("socks: no acceptable auth method")
	}

	// CONNECT with a domain name (lets the exit resolve)
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return err
	}
	resp := make([]byte, 4)
	if _, err := readFull(conn, resp); err != nil {
		return err
	}
	if resp[1] != 0x00 {
		return fmt.Errorf("socks: connect failed, code %d", resp[1])
	}
	// skip bound address
	switch resp[3] {
	case 0x01:
		if _, err := readFull(conn, make([]byte, 4+2)); err != nil {
			return err
		}
	case 0x03:
		n := make([]byte, 1)
		if _, err := readFull(conn, n); err != nil {
			return err
		}
		if _, err := readFull(conn, make([]byte, int(n[0])+2)); err != nil {
			return err
		}
	case 0x04:
		if _, err := readFull(conn, make([]byte, 16+2)); err != nil {
			return err
		}
	default:
		return errors.New("socks: bad address type")
	}
	_ = conn.SetDeadline(time.Time{})
	return nil
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
