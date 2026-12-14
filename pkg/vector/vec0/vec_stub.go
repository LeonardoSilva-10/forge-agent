//go:build !cgo

// Package vec0 wraps the sqlite-vec extension. Without cgo there is no C
// compiler available, so the extension cannot be linked in; Auto becomes a
// no-op and pkg/vector reports that the store is unavailable.
package vec0

// Auto is a no-op in builds without cgo.
func Auto() {}

// Version reports that no extension is linked.
func Version() string { return "" }
