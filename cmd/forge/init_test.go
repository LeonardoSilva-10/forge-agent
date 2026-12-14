package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonardosilva-10/forge-agent/pkg/runtime"
)

func withWorkingDir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Errorf("restore cwd: %v", err)
		}
	})
}

func TestIsValidProjectName(t *testing.T) {
	valid := []string{"ab", "my-agent", "agent_2", "a1", "z9-z9"}
	for _, name := range valid {
		if !isValidProjectName(name) {
			t.Errorf("isValidProjectName(%q) = false, want true", name)
		}
	}

	invalid := []string{
		"", "a", strings.Repeat("a", 65),
		"My-Agent", "agent!", "a b", "..", "a/b", `a\b`,
		"-agent", "_agent", ".agent",
		"con", "CON", "nul", "aux", "com1", "lpt9",
	}
	for _, name := range invalid {
		if isValidProjectName(name) {
			t.Errorf("isValidProjectName(%q) = true, want false", name)
		}
	}
}

func TestCmdInitCreatesAllTemplates(t *testing.T) {
	withWorkingDir(t, t.TempDir())

	for _, tmpl := range []string{"agent", "mcp-server", "rag", "mcp-client"} {
		name := "proj-" + tmpl
		if err := cmdInit([]string{name, "--template=" + tmpl}); err != nil {
			t.Fatalf("cmdInit(%s): %v", tmpl, err)
		}

		for _, rel := range []string{"agent.ts", "forge.json", "README.md", ".gitignore"} {
			if _, err := os.Stat(filepath.Join(name, rel)); err != nil {
				t.Errorf("%s: missing %s: %v", tmpl, rel, err)
			}
		}
		if tmpl == "rag" {
			if _, err := os.Stat(filepath.Join(name, "docs", "example.txt")); err != nil {
				t.Errorf("rag: missing docs/example.txt: %v", err)
			}
		}

		manifest, err := os.ReadFile(filepath.Join(name, "forge.json"))
		if err != nil {
			t.Fatalf("%s: read manifest: %v", tmpl, err)
		}
		if !strings.Contains(string(manifest), `"template": "`+tmpl+`"`) {
			t.Errorf("%s: manifest template mismatch:\n%s", tmpl, manifest)
		}
		if !strings.Contains(string(manifest), `"name": "`+name+`"`) {
			t.Errorf("%s: manifest name not substituted:\n%s", tmpl, manifest)
		}

		agentTS, err := os.ReadFile(filepath.Join(name, "agent.ts"))
		if err != nil {
			t.Fatalf("%s: read agent.ts: %v", tmpl, err)
		}
		if strings.Contains(string(agentTS), "${NAME}") {
			t.Errorf("%s: agent.ts still contains ${NAME}", tmpl)
		}
	}
}

func TestProjectPath(t *testing.T) {
	cases := []struct {
		raw     string
		wantDir string
		want    string
		bad     bool
	}{
		{"my-agent", "my-agent", "my-agent", false},
		{"scratch/test-mcp-client", filepath.Join("scratch", "test-mcp-client"), "test-mcp-client", false},
		{`scratch\test-mcp-client`, filepath.Join("scratch", "test-mcp-client"), "test-mcp-client", false},
		{filepath.Join(t.TempDir(), "abs-agent"), filepath.Join(t.TempDir(), "abs-agent"), "abs-agent", false},
		{"../escape", "", "", true},
		{"scratch/../escape", "", "", true},
		{"nul", "", "", true},
		{"", "", "", true},
	}
	// t.TempDir() returns a fresh path per call, so compare the absolute case
	// against its own base rather than a literal.
	for _, tc := range cases {
		dir, name, err := projectPath(tc.raw)
		if tc.bad {
			if err == nil {
				t.Errorf("projectPath(%q) = (%q, %q), want error", tc.raw, dir, name)
			}
			continue
		}
		if err != nil {
			t.Errorf("projectPath(%q): %v", tc.raw, err)
			continue
		}
		if name != tc.want || filepath.Base(dir) != tc.want {
			t.Errorf("projectPath(%q) = (%q, %q), want name %q", tc.raw, dir, name, tc.want)
		}
		if strings.HasPrefix(tc.raw, "scratch") && dir != tc.wantDir {
			t.Errorf("projectPath(%q) dir = %q, want %q", tc.raw, dir, tc.wantDir)
		}
	}
}

func TestCmdInitAcceptsNestedPath(t *testing.T) {
	withWorkingDir(t, t.TempDir())

	if err := cmdInit([]string{"scratch/nested-agent", "--template=mcp-client"}); err != nil {
		t.Fatalf("cmdInit: %v", err)
	}
	agentTS, err := os.ReadFile(filepath.Join("scratch", "nested-agent", "agent.ts"))
	if err != nil {
		t.Fatalf("read agent.ts: %v", err)
	}
	// The project name is the last path component, not the whole argument.
	if !strings.Contains(string(agentTS), "nested-agent — agent that connects") {
		t.Errorf("project name not derived from the last path component:\n%s", agentTS)
	}
	if strings.Contains(string(agentTS), "scratch/nested-agent") {
		t.Errorf("agent.ts embeds the full path instead of the project name")
	}
}

func TestCmdInitRefusesToOverwrite(t *testing.T) {
	withWorkingDir(t, t.TempDir())

	if err := cmdInit([]string{"dup"}); err != nil {
		t.Fatalf("first init: %v", err)
	}
	err := cmdInit([]string{"dup"})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second init error = %v, want 'already exists'", err)
	}
	if err := cmdInit([]string{"dup", "--force"}); err != nil {
		t.Fatalf("init --force: %v", err)
	}
}

func TestCmdInitRejectsBadInput(t *testing.T) {
	withWorkingDir(t, t.TempDir())

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no name", nil, "missing project name"},
		{"two names", []string{"a1", "b2"}, "expected one project name"},
		{"reserved", []string{"nul"}, "invalid project name"},
		{"unknown flag", []string{"--bogus"}, "unknown flag"},
		{"force without name", []string{"--force"}, "missing project name"},
		{"unknown template", []string{"proj", "--template=nope"}, "unknown template"},
		{"missing template value", []string{"proj", "--template"}, "requires a value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := cmdInit(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("cmdInit(%v) error = %v, want containing %q", tc.args, err, tc.want)
			}
		})
	}

	// A rejected template must not create a directory.
	if _, err := os.Stat("proj"); !os.IsNotExist(err) {
		t.Errorf("directory created despite invalid template: %v", err)
	}
}

func TestParseByteSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		bad  bool
	}{
		{"1024", 1024, false},
		{"64MB", 64 << 20, false},
		{"64m", 64 << 20, false},
		{"1GB", 1 << 30, false},
		{"512KB", 512 << 10, false},
		{"2048B", 2048, false},
		{"", 0, true},
		{"abc", 0, true},
		{"0", 0, true},
		{"-5MB", 0, true},
	}
	for _, tc := range cases {
		got, err := parseByteSize(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("parseByteSize(%q) = %d, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseByteSize(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseByteSize(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseRunArgs(t *testing.T) {
	opts, err := parseRunArgs("run", []string{"agent.ts"})
	if err != nil {
		t.Fatalf("parseRunArgs: %v", err)
	}
	if opts.file != "agent.ts" || opts.timeout != 5*time.Second || opts.maxMemory != 0 {
		t.Fatalf("unexpected defaults: %+v", opts)
	}

	opts, err = parseRunArgs("dev", []string{"--timeout=250ms", "agent.ts", "--max-memory=32MB"})
	if err != nil {
		t.Fatalf("parseRunArgs: %v", err)
	}
	if opts.file != "agent.ts" || opts.timeout != 250*time.Millisecond || opts.maxMemory != 32<<20 {
		t.Fatalf("unexpected flags: %+v", opts)
	}

	opts, err = parseRunArgs("run", []string{"--timeout", "0", "agent.ts"})
	if err != nil || opts.timeout != 0 {
		t.Fatalf("timeout 0 should disable the limit: %+v, %v", opts, err)
	}

	if _, err := parseRunArgs("run", []string{"--nope", "agent.ts"}); err == nil {
		t.Error("unknown flag should fail")
	}
	if _, err := parseRunArgs("run", nil); err == nil {
		t.Error("missing file should fail")
	}
	if _, err := parseRunArgs("run", []string{"a.ts", "b.ts"}); err == nil {
		t.Error("two files should fail")
	}
	if _, err := parseRunArgs("run", []string{"--timeout=soon", "a.ts"}); err == nil {
		t.Error("bad duration should fail")
	}
}

// TestTemplatesTranspile guarantees that every generated agent.ts is valid
// TypeScript before we ship it to users.
func TestTemplatesTranspile(t *testing.T) {
	for name, files := range templates {
		src, ok := files["agent.ts"]
		if !ok {
			t.Fatalf("template %q has no agent.ts", name)
		}
		if _, err := runtime.TransformTypeScript(name+".ts", src); err != nil {
			t.Errorf("template %q does not transpile: %v", name, err)
		}
	}
}
