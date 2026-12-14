# Vendored sqlite-vec

These files are third-party C sources, vendored so `forge` can link the
`vec0` virtual table into a single binary and build with a plain
`go build` (no system SQLite headers, no loadable extension to ship).

| File | Origin |
|---|---|
| `sqlite-vec.c`, `sqlite-vec.h` | [asg017/sqlite-vec](https://github.com/asg017/sqlite-vec) v0.1.6, via `github.com/asg017/sqlite-vec-go-bindings/cgo@v0.1.6` |
| `sqlite3.h` | Public-domain SQLite API header from the amalgamation bundled with `github.com/mattn/go-sqlite3@v1.14.52` (SQLite 3.53.4) |

`sqlite-vec` is dual-licensed MIT OR Apache-2.0. `sqlite3.h` is public
domain.

## Why vendored

Upstream's cgo binding (`sqlite-vec-go-bindings/cgo`) `#include "sqlite3.h"`,
which only resolves when SQLite development headers are installed on the
build machine — not the case on Windows, and not guaranteed in CI. Its WASM
binding (`.../ncruces`) embeds a SQLite build that requires wazero's threads
feature and fails to instantiate with the pinned wazero version. Vendoring
the extension source (≈1 MB) removes both problems and keeps `forge` a
single static binary.

## Updating

1. Copy `sqlite-vec.c` and `sqlite-vec.h` from the new
   `sqlite-vec-go-bindings/cgo` release.
2. Refresh `sqlite3.h` from the `sqlite3-binding.h` of the `mattn/go-sqlite3`
   version in `go.mod` (rename it; the include guard is `SQLITE3_H`, so it is
   API-compatible).
3. `make build && make test` — `pkg/vector` tests exercise `vec_version()`.
