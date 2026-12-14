//go:build cgo

package quickjs

/*
#include <quickjs.h>
#include <stdlib.h>

// Aliases matching the ones in binding.go, so the exported function and the C
// trampoline that calls it agree on the types.
typedef JSValue JSValue_t;
typedef JSContext JSContext_t;
*/
import "C"

import (
	"fmt"
	"os"
	"unsafe"
)

// goCallbackDispatch is the Go half of the JS → Go trampoline. QuickJS calls
// qjs_trampoline (binding.go), which calls this function with the id stored in
// the C function's magic value.
//
// The result is written through `out` instead of being returned by value.
// Returning a 16-byte C struct from an exported Go function relies on the
// exported-function ABI; writing through a caller-provided JSValue pointer is
// simpler and cannot be miscompiled.
//
// Callback arguments are borrowed: they belong to QuickJS and must never be
// freed by Go. The returned value is transferred to QuickJS.
//
//export goCallbackDispatch
func goCallbackDispatch(id C.int, argc C.int, argv *C.JSValue_t, ctx *C.JSContext_t, out *C.JSValue_t) C.int {
	cb, ok := lookupCallback(int(id))
	if !ok || ctx == nil || out == nil {
		return 0
	}
	rt := runtimeForContext(ctx)

	n := int(argc)
	args := make([]Value, n)
	if n > 0 && argv != nil {
		base := unsafe.Pointer(argv)
		size := unsafe.Sizeof(C.JSValue_t{})
		for i := 0; i < n; i++ {
			// argv is an array of 16-byte JSValue structs; index it manually
			// because the length is only known at run time.
			raw := *(*C.JSValue_t)(unsafe.Add(base, uintptr(i)*size))
			args[i] = Value{rt: rt, val: raw, used: true, borrowed: true}
		}
	}

	result, ok := invokeCallback(cb, args)
	if !ok {
		return 0
	}
	if result.rt != nil && result.rt != rt {
		// A callback must not hand back a value owned by another runtime.
		return 0
	}
	if !result.used || result.rt == nil {
		// Zero Value means "return undefined"; `out` is pre-set to undefined
		// by the trampoline.
		return 0
	}
	// Ownership moves to QuickJS: do not Free result here.
	*out = result.val
	return 1
}

// invokeCallback runs a Go callback, converting a panic into a failed call.
// A panic must not unwind through the C frames of the JS engine: that would
// abort the process instead of failing one agent run.
func invokeCallback(cb func(args []Value) Value, args []Value) (result Value, ok bool) {
	defer func() {
		if rec := recover(); rec != nil {
			fmt.Fprintf(os.Stderr, "forge: callback panic: %v\n", rec)
			result, ok = Value{}, false
		}
	}()
	return cb(args), true
}
