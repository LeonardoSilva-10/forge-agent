//go:build cgo

package runtime

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestConsoleLogIsRegistered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.ts")
	if err := os.WriteFile(path, []byte("typeof console_log;"), 0o644); err != nil {
		t.Fatalf("write agent: %v", err)
	}
	a, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	defer a.Close()

	v, err := a.Run()
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	defer v.Free()
	if got := v.ToString(); got != "function" {
		t.Errorf("typeof console_log = %q, want function", got)
	}
}

func TestConsoleLogWritesBufferedLine(t *testing.T) {
	var buf bytes.Buffer
	a := &Agent{out: bufio.NewWriter(&buf)}
	a.consoleLog(nil)
	a.flushOutput()

	// No args renders as an empty line, written through the buffer.
	if got := buf.String(); got != "\n" {
		t.Errorf("consoleLog(nil) wrote %q, want %q", got, "\n")
	}
}
