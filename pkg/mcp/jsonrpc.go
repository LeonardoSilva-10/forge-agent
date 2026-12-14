package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// readLoop reads newline-delimited JSON-RPC messages until the server closes
// stdout or the pipe breaks.
func (c *Client) readLoop() {
	for {
		line, err := c.stdout.ReadBytes('\n')
		if len(line) > 0 {
			c.handleMessage(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.shutdown(fmt.Errorf("mcp: server closed the connection%s", c.stderrSuffix()))
			} else {
				c.shutdown(fmt.Errorf("mcp: read: %w%s", err, c.stderrSuffix()))
			}
			return
		}
	}
}

// incomingMessage is any JSON-RPC message sent by the server: a response to a
// request we made, a notification, or a request the server initiates.
type incomingMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Result  json.RawMessage `json:"result"`
	Error   *jsonRPCError   `json:"error"`
}

// handleMessage dispatches one decoded line.
func (c *Client) handleMessage(line []byte) {
	var msg incomingMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		// Servers sometimes log to stdout despite the spec; ignore noise
		// instead of tearing the connection down.
		return
	}
	if msg.Method != "" {
		c.handleServerMessage(msg)
		return
	}
	id, ok := parseMessageID(msg.ID)
	if !ok {
		return
	}
	c.mu.Lock()
	ch, waiting := c.pending[id]
	c.mu.Unlock()
	if !waiting {
		// Response to a request that was cancelled by its context.
		return
	}
	select {
	case ch <- jsonRPCResponse{ID: id, Result: msg.Result, Error: msg.Error}:
	default:
	}
}

// handleServerMessage answers requests initiated by the server (ping,
// sampling, roots) and ignores notifications. Without a reply the server can
// block forever waiting on us, so unknown methods get a JSON-RPC error.
func (c *Client) handleServerMessage(msg incomingMessage) {
	if _, hasID := parseMessageID(msg.ID); !hasID {
		// Notification (e.g. notifications/message or .../list_changed).
		return
	}
	if msg.Method == "ping" {
		_ = c.writeJSON(serverResponse{JSONRPC: "2.0", ID: msg.ID, Result: map[string]any{}})
		return
	}
	_ = c.writeJSON(serverResponse{
		JSONRPC: "2.0",
		ID:      msg.ID,
		Error: &jsonRPCError{
			Code:    -32601,
			Message: fmt.Sprintf("method not found: %s", msg.Method),
		},
	})
}

// call sends a request and waits for its response.
func (c *Client) call(ctx context.Context, method string, params any) (jsonRPCResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := atomic.AddInt64(&c.nextID, 1)
	ch := make(chan jsonRPCResponse, 1)

	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	req := jsonRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	if err := c.writeJSON(req); err != nil {
		return jsonRPCResponse{}, err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return resp, fmt.Errorf("mcp: %s: %w", method, resp.Error)
		}
		return resp, nil
	case <-c.done:
		return jsonRPCResponse{}, fmt.Errorf("mcp: %s: %w", method, c.transportErr())
	case <-ctx.Done():
		return jsonRPCResponse{}, fmt.Errorf("mcp: %s: %w", method, ctx.Err())
	}
}

// notify sends a JSON-RPC notification (no id, no response).
func (c *Client) notify(method string, params any) error {
	return c.writeJSON(jsonRPCNotification{JSONRPC: "2.0", Method: method, Params: params})
}

// writeJSON encodes v as one newline-terminated JSON-RPC message.
func (c *Client) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("mcp: marshal: %w", err)
	}
	data = append(data, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return errClientClosed
	}
	if _, err := c.stdin.Write(data); err != nil {
		return fmt.Errorf("mcp: write: %w", err)
	}
	return nil
}

// parseMessageID accepts numeric ids (the ones this client sends) and numeric
// string ids, which some servers use when echoing.
func parseMessageID(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, false
	}
	if strings.HasPrefix(s, `"`) {
		unquoted, err := strconv.Unquote(s)
		if err != nil {
			return 0, false
		}
		s = unquoted
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

// tailWriter keeps the last N bytes written to it.
type tailWriter struct {
	limit int
	mu    sync.Mutex
	buf   []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.limit {
		t.buf = t.buf[len(t.buf)-t.limit:]
	}
	return len(p), nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// — JSON-RPC plumbing below —

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// serverResponse is a reply to a request the server initiated. The id is
// echoed verbatim because it may be a number or a string.
type serverResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *jsonRPCError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("json-rpc error %d", e.Code)
	}
	return fmt.Sprintf("%s (code %d)", e.Message, e.Code)
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}
