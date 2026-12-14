//go:build !cgo

package quickjs

import (
	"errors"
	"testing"
)

func TestStubReturnsErrCgoDisabled(t *testing.T) {
	rt, err := NewRuntime()
	if !errors.Is(err, ErrCgoDisabled) {
		t.Fatalf("NewRuntime() error = %v, want ErrCgoDisabled", err)
	}
	if rt != nil {
		t.Fatalf("NewRuntime() runtime = %v, want nil", rt)
	}
}

func TestStubOperationsAreSafe(t *testing.T) {
	rt := &Runtime{}
	if _, err := rt.EvalString("1", "x.ts", EvalTypeGlobal); !errors.Is(err, ErrCgoDisabled) {
		t.Errorf("EvalString error = %v, want ErrCgoDisabled", err)
	}
	if _, err := rt.EvalFile("x.ts", EvalTypeGlobal); !errors.Is(err, ErrCgoDisabled) {
		t.Errorf("EvalFile error = %v, want ErrCgoDisabled", err)
	}
	if err := rt.RegisterFunc("x", nil); !errors.Is(err, ErrCgoDisabled) {
		t.Errorf("RegisterFunc error = %v, want ErrCgoDisabled", err)
	}

	// A zero Value must be inert no matter which method is called.
	var v Value
	v.Free()
	v.Free()
	if got := v.String(); got != "" {
		t.Errorf("String() = %q, want empty", got)
	}
	if got := v.ToString(); got != "" {
		t.Errorf("ToString() = %q, want empty", got)
	}
	if d, ok := v.Float64(); ok || d != 0 {
		t.Errorf("Float64() = %v, %v", d, ok)
	}
	if !v.IsUndefined() {
		t.Error("IsUndefined() = false, want true")
	}
	if v.IsString() || v.IsNumber() {
		t.Error("zero Value should be neither string nor number")
	}
	prop := v.GetProp("x")
	if !prop.IsUndefined() {
		t.Error("GetProp on zero Value should be undefined")
	}
	called := v.Call()
	if !called.IsUndefined() {
		t.Error("Call on zero Value should be undefined")
	}
}
