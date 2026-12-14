//go:build cgo

package quickjs

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Test helpers -----------------------------------------------------------

func newTestRuntime(t *testing.T) *Runtime {
	t.Helper()
	rt, err := NewRuntime()
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	t.Cleanup(rt.Close)
	return rt
}

// evalWithTimeout evaluates code in a goroutine so a deadlock in the
// re-entrant runtime lock surfaces as a test failure instead of a hung suite.
func evalWithTimeout(t *testing.T, rt *Runtime, code string, d time.Duration) (string, error) {
	t.Helper()
	type result struct {
		s   string
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := rt.EvalString(code, "test.js", EvalTypeGlobal)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer v.Free()
		done <- result{s: v.ToString()}
	}()
	select {
	case r := <-done:
		return r.s, r.err
	case <-time.After(d):
		t.Fatalf("evaluation of %q did not finish within %s (deadlock?)", code, d)
		return "", nil
	}
}

func mustEval(t *testing.T, rt *Runtime, code string) string {
	t.Helper()
	got, err := evalWithTimeout(t, rt, code, 10*time.Second)
	if err != nil {
		t.Fatalf("EvalString(%q) error = %v", code, err)
	}
	return got
}

func registerOrFail(t *testing.T, rt *Runtime, name string, fn func(args []Value) Value) {
	t.Helper()
	if err := rt.RegisterFunc(name, fn); err != nil {
		t.Fatalf("RegisterFunc(%q) error = %v", name, err)
	}
}

// Tests ------------------------------------------------------------------

func TestRegisterFuncRoundTrip(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "add", func(args []Value) Value {
		if len(args) != 2 {
			return Value{}
		}
		a, _ := args[0].Float64()
		b, _ := args[1].Float64()
		return rt.NewFloat64(a + b)
	})

	if got := mustEval(t, rt, "add(2, 40)"); got != "42" {
		t.Errorf("add(2, 40) = %q, want %q", got, "42")
	}
	// Strings must survive the JS -> Go -> JS round trip untouched.
	if got := mustEval(t, rt, `add(1, 2) + "!"`); got != "3!" {
		t.Errorf("expression = %q, want %q", got, "3!")
	}
}

func TestCallbackReceivesArguments(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "describe", func(args []Value) Value {
		parts := make([]string, 0, len(args))
		for _, arg := range args {
			switch {
			case arg.IsString():
				parts = append(parts, "s:"+arg.String())
			case arg.IsNumber():
				d, _ := arg.Float64()
				parts = append(parts, fmt.Sprintf("n:%g", d))
			case arg.IsUndefined():
				parts = append(parts, "undefined")
			default:
				parts = append(parts, "other:"+arg.ToString())
			}
		}
		return rt.NewString(strings.Join(parts, "|"))
	})

	got := mustEval(t, rt, `describe("a", 7, undefined)`)
	if got != "s:a|n:7|undefined" {
		t.Errorf("describe(...) = %q, want %q", got, "s:a|n:7|undefined")
	}
}

func TestCallbackReturnsString(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "greet", func(args []Value) Value {
		name := "world"
		if len(args) > 0 && args[0].IsString() {
			name = args[0].String()
		}
		return rt.NewString("hello " + name)
	})

	if got := mustEval(t, rt, `greet("forge")`); got != "hello forge" {
		t.Errorf("greet(forge) = %q", got)
	}
	if got := mustEval(t, rt, `greet()`); got != "hello world" {
		t.Errorf("greet() = %q", got)
	}
}

func TestZeroValueResultBecomesUndefined(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "noop", func(args []Value) Value { return Value{} })

	if got := mustEval(t, rt, "typeof noop()"); got != "undefined" {
		t.Errorf("typeof noop() = %q, want undefined", got)
	}
}

func TestCallbackMayUseRuntime(t *testing.T) {
	// The trampoline fires while EvalString holds the runtime lock. A plain
	// sync.Mutex would deadlock here; jsMutex lets the owning goroutine back in.
	rt := newTestRuntime(t)
	calls := 0
	registerOrFail(t, rt, "reenter", func(args []Value) Value {
		calls++
		// NewUndefined/NewString both take the runtime lock.
		_ = rt.NewUndefined()
		return rt.NewString("re-entered")
	})

	if got := mustEval(t, rt, `reenter() + "/" + reenter()`); got != "re-entered/re-entered" {
		t.Errorf("reenter() = %q", got)
	}
	if calls != 2 {
		t.Errorf("callback ran %d times, want 2", calls)
	}
}

func TestCallbackPanicIsContained(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "boom", func(args []Value) Value {
		panic("callback exploded")
	})

	// A panic must not unwind through the C frames of the engine: the call
	// degrades to undefined and the runtime stays usable.
	if got := mustEval(t, rt, "typeof boom()"); got != "undefined" {
		t.Errorf("typeof boom() = %q, want undefined", got)
	}
	if got := mustEval(t, rt, "1 + 1"); got != "2" {
		t.Errorf("runtime unusable after a callback panic")
	}
}

func TestBorrowedArgsFreeIsNoop(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "drop", func(args []Value) Value {
		for i := range args {
			// Args belong to QuickJS; Free must not release them.
			args[i].Free()
		}
		return Value{}
	})

	// If Free had released the caller's value this would crash or return
	// garbage.
	if got := mustEval(t, rt, `var keep = "kept"; drop(keep); keep`); got != "kept" {
		t.Errorf("value after drop() = %q, want %q", got, "kept")
	}
}

func TestCallbackCannotReturnForeignValue(t *testing.T) {
	rt := newTestRuntime(t)
	other := newTestRuntime(t)
	registerOrFail(t, rt, "foreign", func(args []Value) Value {
		return other.NewString("from the wrong runtime")
	})

	if got := mustEval(t, rt, "typeof foreign()"); got != "undefined" {
		t.Errorf("typeof foreign() = %q, want undefined (foreign value rejected)", got)
	}
}

func TestRegisterFuncReplacesExisting(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "answer", func(args []Value) Value { return rt.NewFloat64(1) })
	registerOrFail(t, rt, "answer", func(args []Value) Value { return rt.NewFloat64(2) })

	if got := mustEval(t, rt, "answer()"); got != "2" {
		t.Errorf("answer() = %q, want 2 (last registration wins)", got)
	}
}

func TestRegisterFuncRejectsBadInput(t *testing.T) {
	rt := newTestRuntime(t)
	cb := func(args []Value) Value { return Value{} }

	if err := rt.RegisterFunc("", cb); err == nil {
		t.Error("RegisterFunc with empty name should fail")
	}
	if err := rt.RegisterFunc("nil", nil); err == nil {
		t.Error("RegisterFunc with nil callback should fail")
	}

	rt.Close()
	if err := rt.RegisterFunc("late", cb); err == nil {
		t.Error("RegisterFunc after Close should fail")
	}
}

func TestConcurrentEvaluations(t *testing.T) {
	rt := newTestRuntime(t)
	registerOrFail(t, rt, "inc", func(args []Value) Value {
		d, _ := args[0].Float64()
		return rt.NewFloat64(d + 1)
	})

	const goroutines, iterations = 8, 50
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				v, err := rt.EvalString("inc(41)", "concurrent.js", EvalTypeGlobal)
				if err != nil {
					errs <- err
					return
				}
				got := v.ToString()
				v.Free()
				if got != "42" {
					errs <- fmt.Errorf("inc(41) = %q, want 42", got)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent eval: %v", err)
	}
}
