package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTransformTypeScriptRegressions covers the cases the prototype's
// line-based stripper corrupted. Each one must transpile without errors and
// without leaving TypeScript-only syntax behind.
func TestTransformTypeScriptRegressions(t *testing.T) {
	cases := []struct {
		name       string
		src        string
		mustNotHas []string
	}{
		{
			name: "ternary with calls at top level",
			src:  `const f = () => 1; const g = () => 2; const x = true ? f() : g(); x;`,
		},
		{
			name:       "inline object type in parameter",
			src:        `function f(o: { a: string }): string { return o.a; } f({ a: "x" });`,
			mustNotHas: []string{": string", "o: {"},
		},
		{
			name:       "class fields and optional field",
			src:        "class A { x: number = 1; y?: string; }\nnew A().x;",
			mustNotHas: []string{": number", ": string"},
		},
		{
			name:       "generics and type annotations",
			src:        `function id<T>(x: T): T { return x; } const n: number = id(1); n;`,
			mustNotHas: []string{"<T>", ": number"},
		},
		{
			name:       "interface and as-cast",
			src:        "interface P { n: number }\nconst p = { n: 1 } as P;\np.n;",
			mustNotHas: []string{"interface P", " as P"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := TransformTypeScript(tc.name+".ts", tc.src)
			if err != nil {
				t.Fatalf("TransformTypeScript: %v", err)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatal("empty output")
			}
			for _, bad := range tc.mustNotHas {
				if strings.Contains(out, bad) {
					t.Errorf("output still contains %q:\n%s", bad, out)
				}
			}
		})
	}
}

func TestTransformTypeScriptReportsLocation(t *testing.T) {
	_, err := TransformTypeScript("broken.ts", "function f(: {}")
	if err == nil {
		t.Fatal("expected a transform error")
	}
	if !strings.Contains(err.Error(), "broken.ts:") {
		t.Errorf("error should mention file:line:col, got: %v", err)
	}
}

func TestExampleAgentTranspiles(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "hello.ts")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	out, err := TransformTypeScript(path, string(src))
	if err != nil {
		t.Fatalf("examples/hello.ts does not transpile: %v", err)
	}
	if !strings.Contains(out, "Hello, ") {
		t.Errorf("unexpected transform output:\n%s", out)
	}
}

func TestNeedsTransform(t *testing.T) {
	yes := []string{"a.ts", "a.TS", "a.tsx", "a.mts", "a.cts", "a.jsx"}
	for _, f := range yes {
		if !NeedsTransform(f) {
			t.Errorf("NeedsTransform(%q) = false, want true", f)
		}
	}
	no := []string{"a.js", "a.mjs", "a.cjs", "a.json", "a"}
	for _, f := range no {
		if NeedsTransform(f) {
			t.Errorf("NeedsTransform(%q) = true, want false", f)
		}
	}
}
