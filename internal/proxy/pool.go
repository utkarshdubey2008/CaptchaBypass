// Package proxy normalises every proxy spelling a vendor list can contain and
// hands out one exit per request.
//
// Accepted on arrival, mixed freely in one list:
//
//	1.2.3.4:8080                     scheme assumed http
//	1.2.3.4:8080:user:pass           the usual pasted vendor line
//	user:pass@1.2.3.4:8080
//	socks5://1.2.3.4:1080
//	socks5://1.2.3.4:1080:user:pass
//	http://user:pass@1.2.3.4:8080
//	host.example:3128:user:p@ss      last field may contain ':' or '@'
//
// Entries are separated by newline, comma, semicolon or whitespace.
package proxy

import (
	"net/url"
	"strings"
	"sync"
)

// Parse turns a list into dial-ready URLs. Bad entries are dropped, never fatal.
func Parse(entries []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range entries {
		for _, piece := range splitList(raw) {
			u, ok := normalise(piece)
			if !ok || seen[u] {
				continue
			}
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// Split separates a vendor blob into individual entries.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t'
	})
}

func normalise(entry string) (string, bool) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return "", false
	}
	scheme := "http"
	if i := strings.Index(entry, "://"); i > 0 {
		scheme = strings.ToLower(entry[:i])
		entry = entry[i+3:]
	}
	switch scheme {
	case "http", "https", "socks4", "socks4a", "socks5", "socks5h":
	default:
		return "", false
	}

	// host:port:user[:pass] is decided before the '@' form. A password may
	// contain '@', and a leading host plus a numeric port is the only
	// unambiguous signal that this is the pasted vendor line.
	parts := strings.Split(entry, ":")
	if len(parts) >= 2 && isNumeric(parts[1]) && looksLikeHost(parts[0]) {
		host := parts[0] + ":" + parts[1]
		if len(parts) == 2 {
			u := &url.URL{Scheme: scheme, Host: host}
			return u.String(), true
		}
		userinfo := strings.Join(parts[2:], ":")
		u := &url.URL{Scheme: scheme, User: parseUser(userinfo), Host: host}
		return u.String(), true
	}

	// user:pass@host:port
	if at := strings.LastIndex(entry, "@"); at >= 0 {
		userinfo, host := entry[:at], entry[at+1:]
		if host == "" {
			return "", false
		}
		if !strings.Contains(userinfo, ":") {
			userinfo += ":"
		}
		u := &url.URL{Scheme: scheme, User: parseUser(userinfo), Host: withPort(host, scheme)}
		return u.String(), true
	}

	// bare host, no port
	if strings.Contains(entry, ".") {
		u := &url.URL{Scheme: scheme, Host: withPort(entry, scheme)}
		return u.String(), true
	}
	return "", false
}

// isNumeric reports whether s is a plain port number.
func isNumeric(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// looksLikeHost keeps a userinfo pair from being mistaken for host:port. Any
// first field with a dot, a bracket, or no dot at all is a host; "user:pass@…"
// never reaches here because its second field carries the '@'.
func looksLikeHost(s string) bool {
	return s != "" && !strings.Contains(s, "@")
}

func parseUser(userinfo string) *url.Userinfo {
	name, pass, _ := strings.Cut(userinfo, ":")
	if pass == "" {
		return url.User(name)
	}
	return url.UserPassword(name, pass)
}

func withPort(host, scheme string) string {
	if strings.Contains(host, ":") || host == "" {
		return host
	}
	switch scheme {
	case "https":
		return host + ":443"
	case "socks4", "socks4a", "socks5", "socks5h":
		return host + ":1080"
	default:
		return host + ":8080"
	}
}

// Pool hands out exits in round-robin order.
type Pool struct {
	mu    sync.Mutex
	items []string
	next  int
}

// New builds a pool from raw entries.
func New(entries ...string) *Pool {
	return &Pool{items: Parse(entries)}
}

// Len reports how many usable entries the pool holds.
func (p *Pool) Len() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.items)
}

// Next returns the following exit, or "" when the pool is empty.
func (p *Pool) Next() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.items) == 0 {
		return ""
	}
	v := p.items[p.next%len(p.items)]
	p.next++
	return v
}

// Redacted strips credentials for logs and JSON echoes.
func Redacted(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Scheme + "://" + u.Host
}
