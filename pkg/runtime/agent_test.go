package runtime

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.ts"))
	if err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Fatalf("Load(missing) error = %v, want a 'cannot read' error", err)
	}
}

func TestLoadDirectory(t *testing.T) {
	_, err := Load(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("Load(dir) error = %v, want a 'is a directory' error", err)
	}
}

func TestSameFilePath(t *testing.T) {
	if !sameFilePath("./a.ts", "a.ts") {
		t.Error("relative forms of the same path should match")
	}
	if sameFilePath("a.ts", "b.ts") {
		t.Error("different files must not match")
	}
	if runtime.GOOS == "windows" {
		if !sameFilePath(`C:\work\Agent.ts`, `c:\WORK\agent.TS`) {
			t.Error("Windows paths must compare case-insensitively")
		}
	}
}
