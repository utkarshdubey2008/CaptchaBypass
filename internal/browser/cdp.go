// Package browser drives a local Chromium over the DevTools protocol.
//
// It exists for the families whose challenge is painted into a canvas or an
// image grid rather than minted over plain HTTPS. The client is deliberately
// small: JSON commands over one websocket, a read loop that demultiplexes
// replies and events, and per-frame JS evaluation by execution context.
//
// Site isolation is disabled at launch (the same flag set the reference solvers
// use), so every frame lives in the page target and a frame is addressed by its
// execution context instead of a separate target session.
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Command is one DevTools request.
type Command struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params any             `json:"params,omitempty"`
	Result json.RawMessage `json:"-"`
	Error  *CmdError       `json:"-"`
}

// CmdError is the protocol-level error a command can return.
type CmdError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *CmdError) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("cdp %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("cdp %d: %s", e.Code, e.Message)
}

type wireReply struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *CmdError       `json:"error"`
}

type wireEvent struct {
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	SessionID string          `json:"sessionId"`
}

// Handler receives an event. It runs on the read goroutine, so anything that
// sends a command must do so from its own goroutine.
type Handler func(sessionID string, params json.RawMessage)

// Client is one websocket to the browser.
type Client struct {
	ws      *websocket.Conn
	writeMu sync.Mutex

	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan wireReply
	events  map[string][]Handler

	closed   chan struct{}
	closeOne sync.Once
	err      error
}

// Dial connects to a DevTools websocket endpoint.
func Dial(ctx context.Context, url string) (*Client, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second, ReadBufferSize: 8 << 20}
	ws, resp, err := dialer.DialContext(ctx, url, nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("devtools dial: %w (http %d)", err, resp.StatusCode)
		}
		return nil, fmt.Errorf("devtools dial: %w", err)
	}
	c := &Client{
		ws:      ws,
		pending: map[int64]chan wireReply{},
		events:  map[string][]Handler{},
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// On registers an event handler. Register before the action that emits it.
func (c *Client) On(method string, h Handler) {
	c.mu.Lock()
	c.events[method] = append(c.events[method], h)
	c.mu.Unlock()
}

// Close tears the socket down.
func (c *Client) Close() error {
	var err error
	c.closeOne.Do(func() {
		close(c.closed)
		err = c.ws.Close()
	})
	return err
}

// Do sends a page-level command and waits for its reply.
func (c *Client) Do(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.DoSession(ctx, "", method, params)
}

// DoSession sends a command on an attached child target session.
func (c *Client) DoSession(ctx context.Context, session, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = struct{}{}
	}
	id := c.nextID.Add(1)
	ch := make(chan wireReply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	envelope := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		envelope["sessionId"] = session
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	c.writeMu.Lock()
	err = c.ws.WriteMessage(websocket.TextMessage, body)
	c.writeMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("%s: write: %w", method, err)
	}

	select {
	case reply := <-ch:
		if reply.Error != nil {
			return nil, reply.Error
		}
		return reply.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closed:
		return nil, errors.New("devtools connection closed")
	}
}

// DoJSON sends a command and unmarshals the reply into out.
func (c *Client) DoJSON(ctx context.Context, method string, params, out any) error {
	raw, err := c.Do(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// DoJSONSession is DoJSON on an attached child target.
func (c *Client) DoJSONSession(ctx context.Context, session, method string, params, out any) error {
	raw, err := c.DoSession(ctx, session, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (c *Client) readLoop() {
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			c.mu.Lock()
			c.err = err
			pending := c.pending
			c.pending = map[int64]chan wireReply{}
			c.mu.Unlock()
			for _, ch := range pending {
				ch <- wireReply{Error: &CmdError{Code: -1, Message: err.Error()}}
			}
			c.Close()
			return
		}
		var probe struct {
			ID        *int64          `json:"id"`
			Method    string          `json:"method"`
			Result    json.RawMessage `json:"result"`
			Error     *CmdError       `json:"error"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			continue
		}
		if probe.ID != nil {
			c.mu.Lock()
			ch := c.pending[*probe.ID]
			c.mu.Unlock()
			if ch != nil {
				ch <- wireReply{ID: *probe.ID, Result: probe.Result, Error: probe.Error}
			}
			continue
		}
		c.mu.Lock()
		handlers := append([]Handler(nil), c.events[probe.Method]...)
		c.mu.Unlock()
		for _, h := range handlers {
			h(probe.SessionID, probe.Params)
		}
	}
}
