package runtime

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// TransformTypeScript transpiles TypeScript into JavaScript that QuickJS can
// evaluate. It replaces the line-based heuristic stripper from the prototype,
// which silently changed semantics (e.g. `cond ? f() : g()` at top level) and
// produced invalid JS for inline object types, class fields and generics.
//
// esbuild is a pure-Go library, so this works in builds without cgo too.
func TransformTypeScript(filename, src string) (string, error) {
	result := api.Transform(src, api.TransformOptions{
		Loader:        loaderFor(filename),
		Target:        api.ES2020,
		Format:        api.FormatDefault,
		Sourcefile:    filename,
		Sourcemap:     api.SourceMapNone,
		LegalComments: api.LegalCommentsNone,
	})
	if len(result.Errors) > 0 {
		return "", formatMessages(filename, result.Errors)
	}
	return string(result.Code), nil
}

// loaderFor picks the esbuild loader from the file extension.
func loaderFor(filename string) api.Loader {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".ts", ".mts", ".cts":
		return api.LoaderTS
	case ".tsx":
		return api.LoaderTSX
	case ".jsx":
		return api.LoaderJSX
	default:
		return api.LoaderJS
	}
}

// NeedsTransform reports whether the file must be transpiled before being
// handed to QuickJS. Plain JavaScript is evaluated as-is.
func NeedsTransform(filename string) bool {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".ts", ".tsx", ".mts", ".cts", ".jsx":
		return true
	default:
		return false
	}
}

// formatMessages turns esbuild diagnostics into one readable error.
func formatMessages(filename string, msgs []api.Message) error {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteString("; ")
		}
		if m.Location != nil {
			fmt.Fprintf(&b, "%s:%d:%d: %s", filename, m.Location.Line, m.Location.Column, m.Text)
		} else {
			fmt.Fprintf(&b, "%s: %s", filename, m.Text)
		}
	}
	return fmt.Errorf("forge: typescript transform failed: %s", b.String())
}
