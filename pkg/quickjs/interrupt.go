//go:build cgo

package quickjs

import (
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// The interrupt registry maps a QuickJS JSRuntime pointer (C memory, never a
// Go pointer) to the atomic deadline of the Go Runtime that owns it. Only the
// deadline is stored, not the Runtime itself, so an abandoned Runtime can
// still be collected and finalized. The C handler may retain this pointer for
// the lifetime of the runtime, so handing it a Go pointer is not allowed.
var interruptRegistry = struct {
	sync.RWMutex
	m map[unsafe.Pointer]*atomic.Int64
}{m: make(map[unsafe.Pointer]*atomic.Int64)}

func registerInterruptTarget(rtPtr unsafe.Pointer, deadline *atomic.Int64) {
	interruptRegistry.Lock()
	interruptRegistry.m[rtPtr] = deadline
	interruptRegistry.Unlock()
}

func unregisterInterruptTarget(rtPtr unsafe.Pointer) {
	interruptRegistry.Lock()
	delete(interruptRegistry.m, rtPtr)
	interruptRegistry.Unlock()
}

// shouldInterrupt is called from C on the evaluating thread. It must be cheap:
// every JS loop iteration and function call polls it.
func shouldInterrupt(rtPtr unsafe.Pointer) bool {
	interruptRegistry.RLock()
	deadline := interruptRegistry.m[rtPtr]
	interruptRegistry.RUnlock()
	if deadline == nil {
		return false
	}
	at := deadline.Load()
	if at == 0 {
		return false
	}
	return time.Now().UnixNano() > at
}

// SetDeadline makes the next evaluation fail with an "interrupted" error once
// t is reached. A zero time disables the deadline. This is the guard against
// agent code such as `while (true) {}` hanging the host process.
func (r *Runtime) SetDeadline(t time.Time) {
	if r.deadline == nil || t.IsZero() {
		r.ClearDeadline()
		return
	}
	r.deadline.Store(t.UnixNano())
}

// ClearDeadline removes any previously configured deadline.
func (r *Runtime) ClearDeadline() {
	if r.deadline != nil {
		r.deadline.Store(0)
	}
}
