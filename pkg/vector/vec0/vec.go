//go:build cgo

// Package vec0 compiles the sqlite-vec extension — the C code behind the
// `vec0` virtual table — into the Forge binary.
//
// sqlite-vec is a loadable SQLite extension. Forge ships it statically instead
// of shipping a .dll/.so next to the binary: the extension is compiled with
// SQLITE_CORE against the SQLite amalgamation that github.com/mattn/go-sqlite3
// already links, and registered as an auto-extension so every connection gets
// the vec0 module. That keeps `forge` a single self-contained executable.
//
// The C sources in this directory are vendored verbatim from
// github.com/asg017/sqlite-vec v0.1.6 (MIT OR Apache-2.0); sqlite3.h is the
// public header of the bundled SQLite amalgamation (public domain). See
// README.md.
package vec0

/*
#cgo CFLAGS: -DSQLITE_CORE -I${SRCDIR}
#cgo !windows LDFLAGS: -lm
#include <stdlib.h>
#include "sqlite-vec.h"
*/
import "C"

// Auto registers sqlite-vec as a SQLite auto-extension. Every connection
// opened after the call has the vec0 module available. Registering twice is
// harmless (SQLite deduplicates auto-extensions); callers should still guard
// with sync.Once so the intent is clear.
func Auto() {
	C.sqlite3_auto_extension((*[0]byte)(C.sqlite3_vec_init))
}

// Version reports the vendored sqlite-vec version string.
func Version() string { return C.SQLITE_VEC_VERSION }
