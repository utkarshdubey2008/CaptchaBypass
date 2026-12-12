// Package envelope defines the single JSON shape every route answers with.
//
// Callers get the same keys whether the exchange granted a token, staged a
// challenge, or failed: ok, solved, status, type and elapsed, plus whatever
// family-specific payload the engine produced. Nothing is ever reported as
// solved unless a real credential came back.
package envelope

import (
	"encoding/json"
	"time"
)

// Status values. Staged is not a failure: the engine answered, it just asked
// for a stronger proof than a plain HTTP exchange can give.
const (
	StatusSolved  = "solved"
	StatusStaged  = "challenge_required"
	StatusFailed  = "failed"
	StatusQueued  = "queued"
	StatusRunning = "running"
	// StatusNotChallenged is the clearance probe result: the origin served the
	// page directly, so nothing had to be cleared.
	StatusNotChallenged = "not_challenged"
)

// Envelope is the response body for every route.
//
// Extra carries family-specific keys that belong at the top level of the JSON
// body (for example "h-captcha-response" or "flow"). Keeping them in a map
// means a new family can add a field without touching this type or any client.
type Envelope struct {
	OK        bool              `json:"ok"`
	Solved    bool              `json:"solved"`
	Status    string            `json:"status"`
	Type      string            `json:"type,omitempty"`
	Token     string            `json:"token,omitempty"`
	TokenLen  int               `json:"token_len,omitempty"`
	Payload   string            `json:"payload,omitempty"`
	Method    string            `json:"method,omitempty"`
	Cookies   map[string]string `json:"cookies,omitempty"`
	UserAgent string            `json:"user_agent,omitempty"`
	Error     string            `json:"error,omitempty"`
	Elapsed   float64           `json:"elapsed"`
	Proxy     string            `json:"masked_proxy,omitempty"`
	ExpiresIn int               `json:"expires_in,omitempty"`
	Detail    map[string]any    `json:"detail,omitempty"`
	Extra     map[string]any    `json:"-"`
}

// Solved marks a successful exchange.
func Solved(kind, token string) *Envelope {
	e := &Envelope{OK: true, Solved: true, Status: StatusSolved, Type: kind, Token: token}
	if token != "" {
		e.TokenLen = len(token)
	}
	return e
}

// Completed marks a successful exchange that reported itself as "completed"
// rather than "solved" (the field-alias used by the token routes).
func Completed(kind, token string) *Envelope {
	e := Solved(kind, token)
	e.Status = "completed"
	return e
}

// Staged marks an honest "the engine wants a challenge" answer.
func Staged(kind, reason string, detail map[string]any) *Envelope {
	return &Envelope{OK: false, Status: StatusStaged, Type: kind, Error: reason, Detail: detail}
}

// Failed marks a transport or parameter fault.
func Failed(kind, reason string) *Envelope {
	return &Envelope{OK: false, Status: StatusFailed, Type: kind, Error: reason}
}

// Put adds a top-level key to the JSON body.
func (e *Envelope) Put(key string, value any) *Envelope {
	if e.Extra == nil {
		e.Extra = make(map[string]any, 4)
	}
	e.Extra[key] = value
	return e
}

// WithToken records the credential and its length.
func (e *Envelope) WithToken(token string) *Envelope {
	e.Token = token
	e.TokenLen = len(token)
	return e
}

// Done stamps elapsed seconds and is the last call before a handler writes.
func (e *Envelope) Done(start time.Time) *Envelope {
	e.Elapsed = round(time.Since(start))
	return e
}

// HTTPStatus maps an envelope to the status code callers expect. Staged stays
// 200 on purpose: the exchange worked, the answer is just "not without a
// browser".
func (e *Envelope) HTTPStatus() int {
	switch {
	case e.Solved:
		return 200
	case e.Status == StatusStaged, e.Status == StatusQueued,
		e.Status == StatusRunning, e.Status == StatusNotChallenged:
		return 200
	default:
		return 502
	}
}

// MarshalJSON emits the flat object described above. The `Extra` map is merged
// at the top level so a family can surface a provider-specific key without a
// struct change, and empty optional fields are omitted exactly like the
// documented contract.
func (e *Envelope) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, 20+len(e.Extra))
	out["ok"] = e.OK
	out["solved"] = e.Solved
	out["status"] = e.Status
	out["elapsed"] = e.Elapsed
	if e.Type != "" {
		out["type"] = e.Type
	}
	if e.Token != "" {
		out["token"] = e.Token
		if e.TokenLen > 0 {
			out["token_len"] = e.TokenLen
		}
	}
	if e.Payload != "" {
		out["payload"] = e.Payload
	}
	if e.Method != "" {
		out["method"] = e.Method
	}
	if len(e.Cookies) > 0 {
		out["cookies"] = e.Cookies
	}
	if e.UserAgent != "" {
		out["user_agent"] = e.UserAgent
	}
	if e.Error != "" {
		out["error"] = e.Error
	}
	if e.Proxy != "" {
		out["masked_proxy"] = e.Proxy
	}
	if e.ExpiresIn != 0 {
		out["expires_in"] = e.ExpiresIn
	}
	if len(e.Detail) > 0 {
		out["detail"] = e.Detail
	}
	for k, v := range e.Extra {
		if _, taken := out[k]; !taken {
			out[k] = v
		}
	}
	return json.Marshal(out)
}

func round(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1e6
}
