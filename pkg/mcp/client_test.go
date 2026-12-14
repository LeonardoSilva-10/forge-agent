package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// TestHelperProcess is not a real test: it is the fake MCP server spawned by
// the tests in this file (the os/exec helper-process pattern, which avoids
// building a second binary).
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("MCP_HELPER_PROCESS") {
	case "1":
		serveFakeServer(os.Stdin, os.Stdout)
	case "crash":
		// Simulates a server that dies before completing the handshake.
		fmt.Fprintln(os.Stderr, "boom: fake server cannot start")
	}
}

// serveFakeServer implements the subset of MCP used by the client: the
// initialize handshake, tools/list and tools/call.
func serveFakeServer(in io.Reader, out io.Writer) {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			continue // notification: no reply
		}

		switch req.Method {
		case "initialize":
			// A notification before the response is legal and common; the
			// client must not mistake it for a response.
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"method":  "notifications/message",
				"params":  map[string]any{"level": "info", "data": "starting"},
			})
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": ProtocolVersion,
					"capabilities":    map[string]any{},
					"serverInfo":      map[string]any{"name": "fake", "version": "0.0.0"},
				},
			})
		case "tools/list":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "echo",
							"description": "echoes the text argument",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "fail",
							"description": "always fails",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name != "echo" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "no such tool: " + p.Name}},
					},
				})
				continue
			}
			text, _ := p.Arguments["text"].(string)
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": "echo: " + text},
						{"type": "text", "text": "!"},
					},
				},
			})
		default:
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}
}

// startFakeServer connects to the helper process and returns a live client.
func startFakeServer(t *testing.T) (*Client, context.Context) {
	t.Helper()
	t.Setenv("MCP_HELPER_PROCESS", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)

	c, err := Connect(ctx, os.Args[0], "-test.run=TestHelperProcess")
	if err != nil {
		cancel()
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, ctx
}

func TestConnectAndListTools(t *testing.T) {
	c, ctx := startFakeServer(t)

	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("got %d tools, want 2: %+v", len(tools), tools)
	}
	if tools[0].Name != "echo" || tools[0].Description != "echoes the text argument" {
		t.Errorf("unexpected first tool: %+v", tools[0])
	}
	if tools[0].InputSchema["type"] != "object" {
		t.Errorf("input schema not decoded: %+v", tools[0].InputSchema)
	}
}

func TestCallTool(t *testing.T) {
	c, ctx := startFakeServer(t)

	got, err := c.CallTool(ctx, "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got != "echo: hi!" {
		t.Errorf("CallTool = %v, want %q", got, "echo: hi!")
	}
}

func TestCallToolReturnsServerError(t *testing.T) {
	c, ctx := startFakeServer(t)

	_, err := c.CallTool(ctx, "fail", nil)
	if err == nil {
		t.Fatal("CallTool(fail) succeeded, want error")
	}
	if !strings.Contains(err.Error(), "no such tool: fail") {
		t.Errorf("error = %v, want it to include the server text", err)
	}
}

func TestConcurrentCallsDispatchByID(t *testing.T) {
	c, ctx := startFakeServer(t)

	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			want := fmt.Sprintf("call-%d", i)
			got, err := c.CallTool(ctx, "echo", map[string]any{"text": want})
			if err != nil {
				errs <- err
				return
			}
			if got != "echo: "+want+"!" {
				errs <- fmt.Errorf("call %d got %v", i, got)
				return
			}
			errs <- nil
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

func TestConnectReportsServerFailure(t *testing.T) {
	t.Setenv("MCP_HELPER_PROCESS", "crash")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c, err := Connect(ctx, os.Args[0], "-test.run=TestHelperProcess")
	if err == nil {
		_ = c.Close()
		t.Fatal("Connect succeeded, want error")
	}
	if !strings.Contains(err.Error(), "boom: fake server cannot start") {
		t.Errorf("error = %v, want the server's stderr included", err)
	}
}

func TestCloseIsIdempotentAndUnblocksCalls(t *testing.T) {
	c, ctx := startFakeServer(t)
	if err := c.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := c.ListTools(ctx); err == nil {
		t.Error("ListTools after Close succeeded, want error")
	}
}

func TestParseMessageID(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
		ok   bool
	}{
		{`7`, 7, true},
		{`"7"`, 7, true},
		{`null`, 0, false},
		{``, 0, false},
		{`"abc"`, 0, false},
	}
	for _, tc := range cases {
		got, ok := parseMessageID(json.RawMessage(tc.raw))
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseMessageID(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}
