//go:build cgo

// Package quickjs provides a Go binding for the QuickJS JavaScript engine
// via cgo. QuickJS is a small, embeddable JavaScript engine created by
// Charlie Gordon and Fabrice Bellard, distributed under the MIT license.
//
// This package exposes a minimal API: create a runtime, evaluate JS source,
// register Go-backed functions callable from JS, and get values back.
// It is the foundation for the Forge agent runtime.
//
// Design notes:
//   - Each Runtime owns one JSRuntime + one JSContext. All operations are
//     serialized by an internal mutex, so a Runtime is safe to use from
//     multiple goroutines (but only one of them runs JS at a time).
//   - Values returned to Go must be Freed() to release the QuickJS reference.
//     Free() and every accessor are safe to call after Close(): they become
//     no-ops instead of dereferencing a freed context.
//   - The engine is created with a memory limit (default 64 MiB) and a JS
//     stack limit. Call SetDeadline to abort runaway scripts: QuickJS polls
//     the interrupt handler on every loop iteration and function call.
//   - RegisterFunc exposes a Go function to JS. Calls arrive through a C
//     trampoline (qjs_trampoline) and re-enter Go in goCallbackDispatch
//     (callback_export.go). Callbacks run on the JS thread while the runtime
//     lock is held, so Runtime is re-entrant for that goroutine only.
package quickjs

/*
#cgo CFLAGS: -I${SRCDIR}/../../deps/quickjs
#cgo linux,amd64 LDFLAGS: ${SRCDIR}/../../deps/quickjs/libquickjs.a -lm -ldl -lpthread
#cgo linux,arm64 LDFLAGS: ${SRCDIR}/../../deps/quickjs/libquickjs.a -lm -ldl -lpthread
#cgo darwin,amd64  LDFLAGS: ${SRCDIR}/../../deps/quickjs/libquickjs.a -lm -lpthread
#cgo darwin,arm64  LDFLAGS: ${SRCDIR}/../../deps/quickjs/libquickjs.a -lm -lpthread
#cgo windows LDFLAGS: ${SRCDIR}/../../deps/quickjs/libquickjs.a

#include <quickjs.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

// Wrapper to evaluate a JS string with explicit length (no strlen assumptions).
static JSValue qjs_eval(JSContext *ctx, const char *code, size_t len,
                        const char *filename, int eval_flags) {
    return JS_Eval(ctx, code, len, filename, eval_flags);
}

// Get a C string from a JSValue, with explicit length. Caller frees with
// JS_FreeCString.
static const char *qjs_to_cstr(JSContext *ctx, JSValueConst v, size_t *plen) {
    return JS_ToCStringLen(ctx, plen, v);
}

// Check if a JSValue is an exception.
static int qjs_is_exception(JSValueConst v) {
    return JS_IsException(v);
}

// Check if a JSValue is undefined.
static int qjs_is_undefined(JSValueConst v) {
    return JS_IsUndefined(v);
}

// Check if a JSValue is a string.
static int qjs_is_string(JSValueConst v) {
    return JS_IsString(v);
}

// Check if a JSValue is a number.
static int qjs_is_number(JSValueConst v) {
    return JS_IsNumber(v);
}

// Get a number (double) from a JSValue. Returns 0 on failure.
static double qjs_to_float64(JSContext *ctx, JSValueConst v, int *ok) {
    double d = 0;
    *ok = (JS_ToFloat64(ctx, &d, v) == 0);
    return d;
}

// Convert a Go string into a JSValue string.
static JSValue qjs_new_string(JSContext *ctx, const char *s, size_t len) {
    return JS_NewStringLen(ctx, s, len);
}

// Convert a Go float64 into a JSValue number.
static JSValue qjs_new_float64(JSContext *ctx, double d) {
    return JS_NewFloat64(ctx, d);
}

// Make an undefined JSValue.
static JSValue qjs_new_undefined(void) {
    JSValue v = JS_UNDEFINED;
    return v;
}

// Free a JSValue's reference (decrements refcount on the JS side).
static void qjs_free(JSContext *ctx, JSValue v) {
    JS_FreeValue(ctx, v);
}

// Refresh the stack-overflow watermark.
//
// QuickJS bounds JS recursion by comparing the current C stack pointer with a
// "stack top" captured when the runtime was created. That comparison is only
// valid on the thread (goroutine) the top was captured on: Go goroutine stacks
// live at unrelated addresses and can move, so a runtime created on one
// goroutine and evaluated on another reports a bogus "stack overflow" before
// the script even starts. Re-anchoring before each outermost JS entry point
// makes the check meaningful per evaluation.
static void qjs_update_stack_top(JSContext *ctx) {
    JS_UpdateStackTop(JS_GetRuntime(ctx));
}

// Get the global object.
static JSValue qjs_global(JSContext *ctx) {
    return JS_GetGlobalObject(ctx);
}

// Get a property of an object by name.
static JSValue qjs_get_prop(JSContext *ctx, JSValueConst obj, const char *name) {
    return JS_GetPropertyStr(ctx, obj, name);
}

// Call a JS function with the given args array.
static JSValue qjs_call(JSContext *ctx, JSValueConst fn,
                        JSValueConst this_obj, int argc, JSValueConst *argv) {
    return JS_Call(ctx, fn, this_obj, argc, argv);
}

// Get exception object from the context (after JS_Eval returns exception).
static JSValue qjs_get_exception(JSContext *ctx) {
    return JS_GetException(ctx);
}

// The interrupt handler is registered on the JSRuntime with the runtime
// pointer itself as opaque data (C memory, so the cgo pointer rules hold).
// The Go side lives in interrupt_export.go; it only needs the opaque pointer.
extern int forgeQuickJSInterrupt(void *rt, void *opaque);

static int forge_interrupt_handler(JSRuntime *rt, void *opaque) {
    (void)rt;
    return forgeQuickJSInterrupt((void *)rt, opaque);
}

static void qjs_set_interrupt(JSRuntime *rt) {
    JS_SetInterruptHandler(rt, forge_interrupt_handler, (void *)rt);
}

// goCallbackDispatch is implemented in Go and exported through cgo's //export
// directive (see callback_export.go). Declared here so the trampoline below
// can call it. The declaration must match the generated prototype exactly.
extern int goCallbackDispatch(int id, int argc, JSValue *argv,
                              JSContext *ctx, JSValue *out);

// Trampoline: invoked by QuickJS whenever a Go-backed function is called.
// `magic` is the id assigned by Runtime.RegisterFunc. The result is written to
// a local (the caller owns it) and undefined is used when the dispatch fails.
static JSValue qjs_trampoline(JSContext *ctx, JSValueConst this_obj,
                              int argc, JSValueConst *argv, int magic) {
    JSValue result = JS_UNDEFINED;
    (void)this_obj;
    // QuickJS hands us `const JSValue *argv`; the Go side only reads it, so the
    // const qualifier can be dropped. Going through uintptr_t keeps GCC quiet
    // about casting away const.
    if (goCallbackDispatch(magic, argc, (JSValue *)(uintptr_t)argv, ctx,
                           &result) == 0) {
        return JS_UNDEFINED;
    }
    return result;
}

// Register a Go-backed JS function under the given name on the global object.
// `id` is the integer handle Go uses to look up the callback.
static int qjs_register_go_func(JSContext *ctx, const char *name, int id) {
    JSValue fn = JS_NewCFunctionMagic(ctx, qjs_trampoline, name, 0,
                                      JS_CFUNC_generic_magic, id);
    if (JS_IsException(fn)) {
        return -1;
    }
    JSValue global = JS_GetGlobalObject(ctx);
    if (JS_IsException(global)) {
        JS_FreeValue(ctx, fn);
        return -1;
    }
    // JS_SetPropertyStr consumes the reference to fn, even on failure.
    int ret = JS_SetPropertyStr(ctx, global, name, fn);
    JS_FreeValue(ctx, global);
    return ret;
}

// Type aliases to avoid bringing JSValueConst etc. into Go.
typedef JSValue JSValue_t;
typedef JSContext JSContext_t;
typedef JSRuntime JSRuntime_t;
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

// ErrNotImplemented is returned by API surface that the prototype does not
// implement yet. Callers must not assume a silent no-op.
//
// RegisterFunc used to return it; the JS → Go bridge is implemented now, so the
// error is only kept for API compatibility and for future stubs.
var ErrNotImplemented = errors.New("quickjs: not implemented in the prototype")

// globalCallbackRegistry maps integer ids to Go callbacks. RegisterFunc
// allocates an id per function and QuickJS stores it as the C function's magic
// value. goCallbackDispatch is a free function (cgo //export cannot be a
// method), so the lookup table has to be package-level.
//
// Entries are removed when the owning Runtime is closed, so hot-reload does not
// accumulate callbacks for dead engines.
var globalCallbackRegistry = struct {
	sync.RWMutex
	m    map[int]func(args []Value) Value
	next int
}{
	m: make(map[int]func(args []Value) Value),
}

// registerCallback stores fn and returns its id.
func registerCallback(fn func(args []Value) Value) int {
	globalCallbackRegistry.Lock()
	defer globalCallbackRegistry.Unlock()
	id := globalCallbackRegistry.next
	globalCallbackRegistry.next++
	globalCallbackRegistry.m[id] = fn
	return id
}

// unregisterCallback drops a single callback. Missing ids are ignored.
func unregisterCallback(id int) {
	globalCallbackRegistry.Lock()
	delete(globalCallbackRegistry.m, id)
	globalCallbackRegistry.Unlock()
}

// lookupCallback resolves an id from the C trampoline.
func lookupCallback(id int) (func(args []Value) Value, bool) {
	globalCallbackRegistry.RLock()
	fn, ok := globalCallbackRegistry.m[id]
	globalCallbackRegistry.RUnlock()
	return fn, ok
}

// contextRegistry maps a QuickJS context to the Runtime that owns it.
// goCallbackDispatch receives only a JSContext pointer and needs the Runtime to
// build Values that work with the rest of the API.
//
// The registry holds a strong reference to the Runtime until Close; a Runtime
// abandoned without Close leaks its entry (as it already leaks its QuickJS
// heap), which is why Close is mandatory.
var contextRegistry = struct {
	sync.RWMutex
	m map[unsafe.Pointer]*Runtime
}{
	m: make(map[unsafe.Pointer]*Runtime),
}

func registerContext(ctx *C.JSContext_t, r *Runtime) {
	contextRegistry.Lock()
	contextRegistry.m[unsafe.Pointer(ctx)] = r
	contextRegistry.Unlock()
}

func unregisterContext(ctx *C.JSContext_t) {
	if ctx == nil {
		return
	}
	contextRegistry.Lock()
	delete(contextRegistry.m, unsafe.Pointer(ctx))
	contextRegistry.Unlock()
}

func runtimeForContext(ctx *C.JSContext_t) *Runtime {
	contextRegistry.RLock()
	r := contextRegistry.m[unsafe.Pointer(ctx)]
	contextRegistry.RUnlock()
	return r
}

// Runtime wraps a JSRuntime + JSContext pair.
type Runtime struct {
	// mu is re-entrant: a JS → Go callback may call back into the Runtime
	// while the evaluation that triggered it still holds the lock.
	mu     jsMutex
	rt     *C.JSRuntime_t
	ctx    *C.JSContext_t
	closed bool

	// cbIDs are the callback ids registered by this Runtime, released on Close.
	cbIDs []int

	// deadline is a Unix-nanos timestamp polled by the interrupt handler.
	// 0 means "no deadline". It is a pointer so the interrupt registry never
	// holds a reference to the Runtime (otherwise the finalizer could never
	// run). See SetDeadline in interrupt.go.
	deadline *atomic.Int64
}

// Value is a handle to a JavaScript value owned by a Runtime.
// Must be Freed when no longer needed to avoid leaks in the QuickJS heap.
//
// Values passed to a Go callback are marked borrowed: QuickJS owns them, they
// are only valid for the duration of the callback, and Free is a no-op on them.
type Value struct {
	rt       *Runtime
	val      C.JSValue_t
	used     bool
	borrowed bool
}

// Eval flags (mirror JS_EVAL_* constants from quickjs.h).
const (
	EvalTypeGlobal = 0 << 0
	EvalTypeModule = 1 << 0
	EvalFlagStrict = 1 << 3
)

const (
	// defaultMemoryLimit is intentionally small: an agent that needs more can
	// raise it explicitly with SetMemoryLimit.
	defaultMemoryLimit = 64 * 1024 * 1024
	// defaultMaxStackSize bounds JS recursion and native stack usage.
	defaultMaxStackSize = 2 * 1024 * 1024
)

// NewRuntime creates a new QuickJS runtime with a 64 MiB heap limit and a
// 2 MiB JS stack limit.
func NewRuntime() (*Runtime, error) {
	rt := C.JS_NewRuntime()
	if rt == nil {
		return nil, errors.New("quickjs: JS_NewRuntime returned nil")
	}
	C.JS_SetMemoryLimit(rt, defaultMemoryLimit)
	C.JS_SetMaxStackSize(rt, defaultMaxStackSize)

	ctx := C.JS_NewContext(rt)
	if ctx == nil {
		C.JS_FreeRuntime(rt)
		return nil, errors.New("quickjs: JS_NewContext returned nil")
	}

	r := &Runtime{rt: rt, ctx: ctx, deadline: new(atomic.Int64)}
	// Wire the interrupt handler before any JS can run.
	C.qjs_set_interrupt(rt)
	registerInterruptTarget(unsafe.Pointer(rt), r.deadline)
	// Make the context resolvable from goCallbackDispatch.
	registerContext(ctx, r)

	// Finalizer as a last-resort guard; Close is idempotent, so calling it
	// unconditionally here is safe even after an explicit Close.
	runtime.SetFinalizer(r, (*Runtime).Close)
	return r, nil
}

// SetMemoryLimit changes the QuickJS heap limit (in bytes). Values <= 0 are
// ignored.
func (r *Runtime) SetMemoryLimit(bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.rt == nil || bytes <= 0 {
		return
	}
	C.JS_SetMemoryLimit(r.rt, C.size_t(bytes))
}

// SetMaxStackSize changes the JS stack limit (in bytes). Values <= 0 are
// ignored.
func (r *Runtime) SetMaxStackSize(bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.rt == nil || bytes <= 0 {
		return
	}
	// The limit is derived from the cached stack top, so refresh it first.
	C.qjs_update_stack_top(r.ctx)
	C.JS_SetMaxStackSize(r.rt, C.size_t(bytes))
}

// refreshStackTopLocked re-anchors the JS stack-overflow watermark to the
// calling goroutine. Only the outermost JS entry point may do this: a nested
// JS -> Go -> JS call must keep the budget the outer evaluation started with.
// The caller must hold r.mu (or be running inside an evaluation that does).
func (r *Runtime) refreshStackTopLocked() {
	if r.ctx == nil || r.mu.depth != 1 {
		return
	}
	C.qjs_update_stack_top(r.ctx)
}

// Close releases the runtime and all associated resources. After Close, the
// Runtime must not be used; outstanding Values become inert.
func (r *Runtime) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	if r.deadline != nil {
		r.deadline.Store(0)
	}
	// Callbacks and the context entry must go away with the engine: their ids
	// are never reused, and holding on to them would keep the Agent alive.
	for _, id := range r.cbIDs {
		unregisterCallback(id)
	}
	r.cbIDs = nil
	unregisterContext(r.ctx)
	if r.rt != nil {
		unregisterInterruptTarget(unsafe.Pointer(r.rt))
	}
	if r.ctx != nil {
		C.JS_FreeContext(r.ctx)
		r.ctx = nil
	}
	if r.rt != nil {
		C.JS_FreeRuntime(r.rt)
		r.rt = nil
	}
}

// EvalString evaluates a JS source string and returns the result.
// filename is used in error messages; evalFlags controls strict mode etc.
// Pass EvalTypeGlobal for top-level eval.
func (r *Runtime) EvalString(code, filename string, evalFlags int) (Value, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx == nil {
		return Value{}, errors.New("quickjs: runtime closed")
	}
	// QuickJS compares the C stack pointer with a watermark captured when the
	// runtime was created. Re-anchor it to this goroutine before running.
	r.refreshStackTopLocked()
	cCode := C.CString(code)
	cFile := C.CString(filename)
	defer C.free(unsafe.Pointer(cCode))
	defer C.free(unsafe.Pointer(cFile))

	result := C.qjs_eval(r.ctx, cCode, C.size_t(len(code)), cFile, C.int(evalFlags))
	if C.qjs_is_exception(result) != 0 {
		C.qjs_free(r.ctx, result)
		return Value{}, r.exceptionError(filename)
	}
	return Value{rt: r, val: result, used: true}, nil
}

// exceptionError converts the pending JS exception into a Go error. The caller
// must hold r.mu.
func (r *Runtime) exceptionError(filename string) error {
	exc := C.qjs_get_exception(r.ctx)
	if C.qjs_is_exception(exc) != 0 {
		return fmt.Errorf("quickjs: exception while reading exception (%s)", filename)
	}
	defer C.qjs_free(r.ctx, exc)

	// The property names passed to JS_GetPropertyStr are plain C strings that
	// we own; they must be freed (this used to leak one allocation per error).
	cMsg := C.CString("message")
	msgVal := C.qjs_get_prop(r.ctx, exc, cMsg)
	C.free(unsafe.Pointer(cMsg))
	defer C.qjs_free(r.ctx, msgVal)

	cName := C.CString("name")
	nameVal := C.qjs_get_prop(r.ctx, exc, cName)
	C.free(unsafe.Pointer(cName))
	defer C.qjs_free(r.ctx, nameVal)

	name := valueToGoString(r.ctx, nameVal)
	msg := valueToGoString(r.ctx, msgVal)
	if msg == "" {
		msg = valueToGoString(r.ctx, exc)
	}
	if msg == "" {
		msg = "(exception without message)"
	}
	if name != "" {
		return fmt.Errorf("quickjs: %s: %s (%s)", name, msg, filename)
	}
	return fmt.Errorf("quickjs: %s (%s)", msg, filename)
}

// valueToGoString converts any JSValue to a Go string, returning "" when the
// conversion fails.
func valueToGoString(ctx *C.JSContext_t, v C.JSValue_t) string {
	var plen C.size_t
	cstr := C.qjs_to_cstr(ctx, v, &plen)
	if cstr == nil {
		return ""
	}
	defer C.JS_FreeCString(ctx, cstr)
	return C.GoStringN(cstr, C.int(plen))
}

// EvalFile is a convenience wrapper for EvalString that reads the file and
// uses its path as the filename for error reporting.
func (r *Runtime) EvalFile(path string, evalFlags int) (Value, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return Value{}, fmt.Errorf("quickjs: read %s: %w", path, err)
	}
	return r.EvalString(string(src), path, evalFlags)
}

// Value methods ----------------------------------------------------------

func noopRelease() {}

// access makes the value safe to dereference and returns its QuickJS context
// plus the matching release function, which the caller must invoke.
//
// Borrowed values (callback arguments) skip the runtime lock: QuickJS calls
// into Go from inside an evaluation that already holds it, so re-taking it is
// pointless overhead. The lock is re-entrant and would not deadlock either way.
func (v *Value) access() (ctx *C.JSContext_t, release func(), ok bool) {
	if v == nil || v.rt == nil || !v.used {
		return nil, noopRelease, false
	}
	if v.borrowed {
		// Close() cannot run while we are inside the JS evaluation: it waits
		// for the lock this goroutine holds.
		if v.rt.closed || v.rt.ctx == nil {
			return nil, noopRelease, false
		}
		return v.rt.ctx, noopRelease, true
	}
	v.rt.mu.Lock()
	if v.rt.closed || v.rt.ctx == nil {
		v.rt.mu.Unlock()
		return nil, noopRelease, false
	}
	return v.rt.ctx, v.rt.mu.Unlock, true
}

// Free releases the JS-side reference. Idempotent and safe after Close.
// It is a no-op for callback arguments, which are owned by QuickJS.
func (v *Value) Free() {
	if v == nil || v.rt == nil {
		return
	}
	if v.borrowed {
		// Dropping QuickJS's own reference here would be a use-after-free.
		v.used = false
		return
	}
	v.rt.mu.Lock()
	defer v.rt.mu.Unlock()
	if !v.used {
		return
	}
	v.used = false
	if v.rt.closed || v.rt.ctx == nil {
		return
	}
	C.qjs_free(v.rt.ctx, v.val)
}

// String returns the JS string value as a Go string.
// Returns "" if the value is not a string (use ToString for a conversion).
func (v *Value) String() string {
	ctx, release, ok := v.access()
	if !ok {
		return ""
	}
	defer release()
	if C.qjs_is_string(v.val) == 0 {
		return ""
	}
	return valueToGoString(ctx, v.val)
}

// ToString converts the value to a string using the JS ToString algorithm.
// Returns "" if the conversion throws or the value is no longer valid.
func (v *Value) ToString() string {
	ctx, release, ok := v.access()
	if !ok {
		return ""
	}
	defer release()
	return valueToGoString(ctx, v.val)
}

// Float64 returns the JS number value as a Go float64.
// Returns 0, false if the value is not a number.
func (v *Value) Float64() (float64, bool) {
	ctx, release, ok := v.access()
	if !ok {
		return 0, false
	}
	defer release()
	var cOK C.int
	d := C.qjs_to_float64(ctx, v.val, &cOK)
	return float64(d), cOK != 0
}

// IsUndefined reports whether the value is JS undefined. Invalid values are
// treated as undefined.
func (v *Value) IsUndefined() bool {
	_, release, ok := v.access()
	if !ok {
		return true
	}
	defer release()
	return C.qjs_is_undefined(v.val) != 0
}

// IsString reports whether the value is a JS string.
func (v *Value) IsString() bool {
	_, release, ok := v.access()
	if !ok {
		return false
	}
	defer release()
	return C.qjs_is_string(v.val) != 0
}

// IsNumber reports whether the value is a JS number.
func (v *Value) IsNumber() bool {
	_, release, ok := v.access()
	if !ok {
		return false
	}
	defer release()
	return C.qjs_is_number(v.val) != 0
}

// Global returns the global object as a Value. Caller must Free it.
func (r *Runtime) Global() Value {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx == nil {
		return Value{}
	}
	v := C.qjs_global(r.ctx)
	return Value{rt: r, val: v, used: true}
}

// GetProp returns a named property of the value. Caller must Free the result.
func (v *Value) GetProp(name string) Value {
	ctx, release, ok := v.access()
	if !ok {
		return Value{}
	}
	defer release()
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	prop := C.qjs_get_prop(ctx, v.val, cName)
	return Value{rt: v.rt, val: prop, used: true}
}

// Call invokes a JS function value with the given args, using `undefined` as
// `this`. Returns an invalid Value if the receiver is not usable.
func (v *Value) Call(args ...Value) Value {
	ctx, release, ok := v.access()
	if !ok {
		return Value{}
	}
	defer release()
	// A Go-initiated call is a JS entry point too: make sure the stack
	// watermark matches this goroutine (a nested call from a callback keeps
	// the outer budget because the lock depth is > 1).
	if !v.borrowed {
		v.rt.refreshStackTopLocked()
	}
	// Build argv array. We must NOT free args here — they belong to the caller.
	// Passing &cArgs[0] with zero args would panic; QuickJS accepts NULL/0.
	var argv *C.JSValue_t
	var cArgs []C.JSValue_t
	if len(args) > 0 {
		cArgs = make([]C.JSValue_t, len(args))
		for i, a := range args {
			// Values are only meaningful inside the runtime that created them.
			// Mixing runtimes would pass a foreign JSValue to this context.
			if a.rt != v.rt || !a.used {
				return Value{}
			}
			cArgs[i] = a.val
		}
		argv = &cArgs[0]
	}
	undef := C.qjs_new_undefined()
	defer C.qjs_free(ctx, undef)
	result := C.qjs_call(ctx, v.val, undef, C.int(len(args)), argv)
	return Value{rt: v.rt, val: result, used: true}
}

// RegisterFunc exposes a Go function as a global JS function under the given
// name. The Go callback receives a slice of Value (the args); arg Values are
// borrowed from QuickJS — do not Free them, and do not keep them after the
// callback returns.
//
// The callback runs synchronously on the goroutine evaluating JS, while the
// runtime lock is held. It may therefore call other Runtime methods (e.g.
// NewString, NewUndefined) thanks to the re-entrant lock.
//
// Registering the same name twice replaces the previous binding; the old
// callback is still released when the Runtime is closed.
func (r *Runtime) RegisterFunc(name string, fn func(args []Value) Value) error {
	if name == "" {
		return errors.New("quickjs: RegisterFunc requires a name")
	}
	if fn == nil {
		return errors.New("quickjs: RegisterFunc requires a callback")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx == nil {
		return errors.New("quickjs: runtime closed")
	}
	id := registerCallback(fn)
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	if rc := C.qjs_register_go_func(r.ctx, cName, C.int(id)); rc < 0 {
		unregisterCallback(id)
		return fmt.Errorf("quickjs: RegisterFunc(%q): could not define global", name)
	}
	r.cbIDs = append(r.cbIDs, id)
	return nil
}

// NewFloat64 creates a JS number value. Caller must Free it.
func (r *Runtime) NewFloat64(d float64) Value {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx == nil {
		return Value{}
	}
	v := C.qjs_new_float64(r.ctx, C.double(d))
	return Value{rt: r, val: v, used: true}
}

// NewString creates a JS string value. Caller must Free it.
func (r *Runtime) NewString(s string) Value {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx == nil {
		return Value{}
	}
	cStr := C.CString(s)
	defer C.free(unsafe.Pointer(cStr))
	v := C.qjs_new_string(r.ctx, cStr, C.size_t(len(s)))
	return Value{rt: r, val: v, used: true}
}

// NewUndefined returns a JS undefined value.
func (r *Runtime) NewUndefined() Value {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx == nil {
		return Value{}
	}
	v := C.qjs_new_undefined()
	// JS_UNDEFINED has no reference count, but marking it "used" keeps the
	// ownership model uniform: Free() is a harmless no-op for it.
	return Value{rt: r, val: v, used: true}
}
