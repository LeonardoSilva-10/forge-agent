//go:build !cgo

// Package quickjs provides a Go binding for the QuickJS JavaScript engine.
//
// This file implements a build-tag fallback for builds without cgo. It keeps
// the exact public API of the real binding so that the rest of Forge (CLI,
// scaffolding, tests) compiles on any platform, while every operation that
// would need the engine returns ErrCgoDisabled instead of panicking or
// failing at link time.
//
// Build the real engine with: make deps && make build  (CGO_ENABLED=1)
package quickjs

import (
	"errors"
	"time"
)

// ErrCgoDisabled is returned by every engine operation when Forge was built
// without cgo. Callers should surface it as a configuration error, not as a
// JavaScript error.
var ErrCgoDisabled = errors.New("quickjs: this forge binary was built without cgo " +
	"(rebuild with CGO_ENABLED=1 and deps/quickjs/libquickjs.a present)")

// Runtime is the no-cgo placeholder. It is non-nil so callers can Close it.
type Runtime struct {
	closed bool
}

// Value is the no-cgo placeholder of a JavaScript value.
type Value struct {
	rt   *Runtime
	used bool
}

// Eval flags (mirror JS_EVAL_* constants from quickjs.h).
const (
	EvalTypeGlobal = 0 << 0
	EvalTypeModule = 1 << 0
	EvalFlagStrict = 1 << 3
)

// NewRuntime always fails on !cgo builds.
func NewRuntime() (*Runtime, error) { return nil, ErrCgoDisabled }

// Close is a no-op.
func (r *Runtime) Close() {}

// SetMemoryLimit is a no-op.
func (r *Runtime) SetMemoryLimit(bytes int64) {}

// SetMaxStackSize is a no-op.
func (r *Runtime) SetMaxStackSize(bytes int64) {}

// SetDeadline is a no-op.
func (r *Runtime) SetDeadline(t time.Time) {}

// ClearDeadline is a no-op.
func (r *Runtime) ClearDeadline() {}

// EvalString always fails on !cgo builds.
func (r *Runtime) EvalString(code, filename string, evalFlags int) (Value, error) {
	return Value{}, ErrCgoDisabled
}

// EvalFile always fails on !cgo builds.
func (r *Runtime) EvalFile(path string, evalFlags int) (Value, error) {
	return Value{}, ErrCgoDisabled
}

// Global returns an invalid Value on !cgo builds.
func (r *Runtime) Global() Value { return Value{} }

// NewString returns an invalid Value on !cgo builds.
func (r *Runtime) NewString(s string) Value { return Value{} }

// NewFloat64 returns an invalid Value on !cgo builds.
func (r *Runtime) NewFloat64(d float64) Value { return Value{} }

// NewUndefined returns an invalid Value on !cgo builds.
func (r *Runtime) NewUndefined() Value { return Value{} }

// RegisterFunc always fails on !cgo builds.
func (r *Runtime) RegisterFunc(name string, fn func(args []Value) Value) error {
	return ErrCgoDisabled
}

// Free is a no-op.
func (v *Value) Free() {}

// String returns "" on !cgo builds.
func (v *Value) String() string { return "" }

// ToString returns "" on !cgo builds.
func (v *Value) ToString() string { return "" }

// Float64 returns 0, false on !cgo builds.
func (v *Value) Float64() (float64, bool) { return 0, false }

// IsUndefined reports whether the value is JS undefined.
func (v *Value) IsUndefined() bool { return !v.valid() }

// IsString always reports false on !cgo builds.
func (v *Value) IsString() bool { return false }

// IsNumber always reports false on !cgo builds.
func (v *Value) IsNumber() bool { return false }

// GetProp returns an invalid Value on !cgo builds.
func (v *Value) GetProp(name string) Value { return Value{} }

// Call returns an invalid Value on !cgo builds.
func (v *Value) Call(args ...Value) Value { return Value{} }

func (v *Value) valid() bool { return v.rt != nil && v.used }
