// Package mcp implements a Model Context Protocol (MCP) client.
//
// Transport is stdio only (the server runs as a subprocess): messages are
// JSON-RPC 2.0 objects encoded as one newline-delimited JSON document per
// line. The client performs the initialize handshake, lists tools and calls
// them. SSE and WebSocket transports are out of scope for the prototype.
//
// Spec: https://modelcontextprotocol.io/specification
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// ProtocolVersion is the MCP revision requested during the handshake.
	// Servers may answer with an older revision; that is accepted because the
	// handshake and the tools API used here are stable across revisions.
	ProtocolVersion = "2025-06-18"

	// maxStderrTail caps how much of the server's stderr is kept for error
	// messages. MCP servers log to stderr; keeping a small tail makes a failed
	// handshake debuggable without echoing server noise during normal runs.
	maxStderrTail = 4 << 10

	// closeGrace is how long Close waits for the server to exit after stdin
	// reaches EOF before killing the process.
	closeGrace = 500 * time.Millisecond
)

// errClientClosed is the transport error reported to callers waiting on a
// request when the client (or the server) goes away.
var errClientClosed = errors.New("mcp: client closed")

// Client is a connection to one MCP server over stdio.
//
// A Client is safe for concurrent use: pending requests are keyed by JSON-RPC
// id and the reader goroutine dispatches each response to its caller.
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *tailWriter

	// writeMu serializes writes to the server's stdin.
	writeMu sync.Mutex

	// mu guards pending.
	mu      sync.Mutex
	pending map[int64]chan jsonRPCResponse

	nextID int64

	// done is closed once the connection is unusable (server exit or Close).
	done     chan struct{}
	doneOnce sync.Once

	errMu sync.Mutex
	err   error

	closeOnce sync.Once
	closeErr  error
}

// Tool is a tool exposed by an MCP server.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Connect spawns the MCP server subprocess and performs the initialize
// handshake. The context bounds the handshake; callers that need a longer
// startup budget (e.g. `npx` downloading a package) should pass one.
func Connect(ctx context.Context, command string, args ...string) (*Client, error) {
	if command == "" {
		return nil, errors.New("mcp: Connect requires a command")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	cmd := exec.Command(command, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp: stdin pipe for %s: %w", command, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("mcp: stdout pipe for %s: %w", command, err)
	}
	stderr := &tailWriter{limit: maxStderrTail}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("mcp: start %s: %w", command, err)
	}

	c := &Client{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  bufio.NewReaderSize(stdout, 64*1024),
		stderr:  stderr,
		pending: make(map[int64]chan jsonRPCResponse),
		done:    make(chan struct{}),
	}
	go c.readLoop()

	if _, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "forge", "version": "0.0.1"},
	}); err != nil {
		// A half-initialized server must not be left running. Close waits for
		// the process, which also lets the stderr capture finish before the
		// error message is built.
		_ = c.Close()
		return nil, fmt.Errorf("mcp: initialize: %w%s", err, c.stderrSuffix())
	}

	// The initialized notification completes the handshake; servers may start
	// accepting tools/* only after it.
	if err := c.notify("notifications/initialized", map[string]any{}); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mcp: notify initialized: %w%s", err, c.stderrSuffix())
	}
	return c, nil
}

// ListTools returns the tools exposed by the server.
//
// Pagination (nextCursor) is not followed yet: every server used by the
// prototype returns all tools in one page.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	resp, err := c.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var wrapper struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &wrapper); err != nil {
		return nil, fmt.Errorf("mcp: parse tools: %w", err)
	}
	return wrapper.Tools, nil
}

// CallTool invokes a tool by name with the given arguments.
//
// The return value is the tool's textual output: MCP returns a content array,
// and the text items are concatenated. When a server reports a tool error
// (isError), the text is returned as a Go error instead.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (any, error) {
	if name == "" {
		return nil, errors.New("mcp: CallTool requires a tool name")
	}
	if args == nil {
		args = map[string]any{}
	}
	resp, err := c.call(ctx, "tools/call", map[string]any{
		"name": name, "arguments": args,
	})
	if err != nil {
		return nil, err
	}

	var wrapper struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(resp.Result, &wrapper); err != nil {
		return nil, fmt.Errorf("mcp: parse call result: %w", err)
	}

	var sb strings.Builder
	for _, item := range wrapper.Content {
		if item.Type == "text" {
			sb.WriteString(item.Text)
		}
	}
	text := sb.String()

	if wrapper.IsError {
		if text == "" {
			text = "tool reported an error"
		}
		return nil, fmt.Errorf("mcp: tool %q: %s", name, text)
	}
	if text == "" && len(resp.Result) > 0 {
		// Non-text content (images, resources) or structuredContent: expose the
		// raw JSON rather than an empty string.
		return string(resp.Result), nil
	}
	return text, nil
}

// Close shuts down the MCP server subprocess. It is safe to call multiple
// times; only the first call does work.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		// Closing stdin is the polite shutdown signal: well-behaved servers
		// exit when they see EOF.
		if c.stdin != nil {
			if err := c.stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				c.closeErr = err
			}
		}
		c.shutdown(errClientClosed)

		if c.cmd != nil && c.cmd.Process != nil {
			waited := make(chan struct{})
			go func() {
				_ = c.cmd.Wait()
				close(waited)
			}()
			select {
			case <-waited:
			case <-time.After(closeGrace):
				_ = c.cmd.Process.Kill()
				<-waited
			}
		}
	})
	return c.closeErr
}

// shutdown records the first transport error and unblocks waiting callers.
func (c *Client) shutdown(err error) {
	c.errMu.Lock()
	if c.err == nil && err != nil {
		c.err = err
	}
	c.errMu.Unlock()
	c.doneOnce.Do(func() { close(c.done) })
}

// transportErr returns the error that ended the connection.
func (c *Client) transportErr() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if c.err != nil {
		return c.err
	}
	return errClientClosed
}

// stderrSuffix renders the captured server stderr (if any) for an error.
func (c *Client) stderrSuffix() string {
	if c.stderr == nil {
		return ""
	}
	s := strings.TrimSpace(c.stderr.String())
	if s == "" {
		return ""
	}
	return " (server stderr: " + s + ")"
}
