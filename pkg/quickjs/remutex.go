//go:build cgo

package quickjs

import (
	"bytes"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
)

// jsMutex is a re-entrant mutex that serialises access to a QuickJS context.
//
// QuickJS is not thread-safe, so every Runtime operation takes this lock.
// JavaScript can call back into Go while an evaluation is in progress; the
// callback runs on the same goroutine and may use the Runtime that registered
// it (for example `rt.NewUndefined()` from a console_log callback). With a
// plain sync.Mutex that re-entry would deadlock, so the lock remembers its
// owner goroutine and lets only that goroutine in again while every other
// goroutine keeps waiting.
type jsMutex struct {
	mu    sync.Mutex
	owner atomic.Int64 // goroutine id holding the lock, 0 when free
	depth int          // recursion depth; written only by the owner
}

// fallbackSeq hands out ids when the goroutine header cannot be parsed. The
// values are negative so they never match a real goroutine id: losing
// re-entrancy is far better than mistaking another goroutine for the owner.
var fallbackSeq atomic.Int64

// Lock acquires the mutex, or bumps the recursion depth when the calling
// goroutine already holds it.
func (m *jsMutex) Lock() {
	gid := goroutineID()
	if m.owner.Load() == gid {
		m.depth++
		return
	}
	m.mu.Lock()
	m.owner.Store(gid)
	m.depth = 1
}

// Unlock releases one level of the lock.
func (m *jsMutex) Unlock() {
	m.depth--
	if m.depth > 0 {
		return
	}
	// Clear the owner before releasing the mutex: a goroutine that observes a
	// free owner will block on mu.Lock until we are really out.
	m.owner.Store(0)
	m.mu.Unlock()
}

// goroutineID returns the id of the calling goroutine.
//
// Go exposes no API for this. The runtime stack header ("goroutine N
// [running]:") is stable, and parsing it costs a few hundred nanoseconds,
// which only shows up at the JS/Go call boundary.
func goroutineID() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	rest, ok := bytes.CutPrefix(buf[:n], []byte("goroutine "))
	if !ok {
		return -fallbackSeq.Add(1)
	}
	i := bytes.IndexByte(rest, ' ')
	if i < 0 {
		return -fallbackSeq.Add(1)
	}
	id, err := strconv.ParseInt(string(rest[:i]), 10, 64)
	if err != nil || id <= 0 {
		return -fallbackSeq.Add(1)
	}
	return id
}
