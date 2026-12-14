//go:build cgo

package quickjs

/*
#include <stdint.h>
*/
import "C"

import "unsafe"

// forgeQuickJSInterrupt is the Go side of the QuickJS interrupt handler.
// The C trampoline (forge_interrupt_handler in binding.go) calls it with the
// JSRuntime pointer it was registered with.
//
// NOTE: this file must not contain C definitions in its preamble; cgo only
// allows declarations next to //export.
//
//export forgeQuickJSInterrupt
func forgeQuickJSInterrupt(rt unsafe.Pointer, opaque unsafe.Pointer) C.int {
	if shouldInterrupt(opaque) {
		return 1
	}
	return 0
}
