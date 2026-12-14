# Forge — The runtime for AI agents

> Single binary · Native MCP · Built-in vector store · 10× faster cold start than Python+LangChain

Forge is a single-binary AI agent runtime written in Go. It embeds
QuickJS (via cgo) to execute TypeScript agents, with the goal of
replacing the fragmented Python+LangChain stack with one cohesive
binary.

**Status:** v0.0.2-prototype. Phase 1 technical validation complete.
Not production-ready. Open source.

---

## About this project

An open-source side project demonstrating:
- Embedding C libraries in Go via cgo (QuickJS, sqlite-vec)
- Cross-platform build tooling (macOS, Linux, Windows)
- The MCP protocol and its ecosystem
- Honest engineering in public (limitations, bugs)

---

## What works today

- ✅ `forge init` — scaffold a new agent (4 templates: `agent`, `mcp-server`, `rag`, `mcp-client`)
- ✅ `forge run` — execute an agent once
- ✅ `forge dev` — hot-reload on save (~50 ms latency, debounced)
- ✅ `forge version` — ~2 ms cold start
- ✅ `--timeout` / `--max-memory` — enforced by a QuickJS interrupt handler
  and a heap cap (`while (true) {}` is aborted instead of hanging the host)
- ✅ TypeScript via esbuild's Go API (`api.Transform`, ES2020) — no heuristic
  line stripper, no data-loss on ternaries/object types/generics
- ✅ Native MCP client — connects to real MCP servers (filesystem, GitHub, everything)
- ✅ Built-in vector store — SQLite + sqlite-vec, works for ≤10k vectors at 1536 dim
- ✅ Go↔JS callback trampoline — `console_log`, `forge_mcp_*`, `forge_vector_*` exposed
- ✅ `CGO_ENABLED=0` builds still support `forge init` and `forge version`
  (a stub package keeps the API compiling and returns `ErrCgoDisabled` on `run`/`dev`)

## Known limitations (honest)

- Vector store does NOT hit the published perf targets at 100k vectors. It
  is a brute-force KNN scan (sqlite-vec has no ANN index yet), and storage is
  raw float32 (`dim × 4` bytes/row, ~592 MB at 100k × 1536). The fix is an
  HNSW index.
- MCP tool calls are synchronous inside JS callbacks. A hung tool
  blocks the agent entirely. Async callbacks are future work; use tool
  timeouts (context-based) in the meantime.
- Windows binary requires `libwinpthread-1.dll` next to `forge.exe`
  (auto-copied by `build.ps1`). Smart App Control / Defender may block the
  unsigned binary until Authenticode signing lands. If Windows blocks
  `bin\forge.exe`, run the equivalent `go run ./cmd/forge ...` or build via
  WSL2/MSYS2.
- TypeScript support is a transform, not a type checker: no source maps in
  runtime stack traces, and `forge dev` re-executes the whole file (no
  incremental module reloading, no state carry-over).
- The engine binding targets Linux/macOS (amd64/arm64) and Windows with
  MinGW; other targets need their own `#cgo LDFLAGS`.

---

## Quick start

### Prerequisites

- **Go 1.23+** — https://go.dev/dl/
- **C compiler** (for cgo, required by QuickJS):
  - macOS: `xcode-select --install`
  - Linux: `apt install build-essential` (or `dnf install gcc make`)
  - Windows: [TDM-GCC](https://jmeubank.github.io/tdm-gcc/) (one-click) or MSYS2 + mingw-w64
- **Git** (for cloning QuickJS during first build)

### macOS / Linux / Windows-Git-Bash

```bash
git clone https://github.com/LeonardoSilva-10/forge-agent.git forge-agent
cd forge-agent
make deps     # one-time: clone & build QuickJS (~30s)
make build    # compile forge binary (~5s)
make run      # run examples/hello.ts
```

### Windows PowerShell (no make required)

```powershell
git clone https://github.com/LeonardoSilva-10/forge-agent.git forge-agent
Set-Location forge-agent
.\build.ps1 deps    # one-time: clone & build QuickJS
.\build.ps1 build   # compile forge.exe (+ copies libwinpthread-1.dll)
.\build.ps1 run     # run examples/hello.ts
```

### Verify it works

```bash
forge version
# Output:
# forge 0.0.2-prototype
# quickjs linked via cgo: true
```

### No C compiler? Still scaffold

`init` and `version` work on any build, including `CGO_ENABLED=0`:

```bash
CGO_ENABLED=0 go build -o bin/forge ./cmd/forge
./bin/forge init my-agent --template=rag
./bin/forge version        # quickjs linked via cgo: false
```

### Install via Go modules

You can also install the CLI directly (this is a no-cgo build, so `init` and
`version` work; `run`/`dev` need a cgo build — see Quick start):

```bash
CGO_ENABLED=0 go install github.com/leonardosilva-10/forge-agent/cmd/forge@latest
```

---

## Scaffold a new agent

```bash
# Default agent template (calls a stub LLM)
forge init my-agent

# MCP server template (exposes tools to other agents)
forge init my-mcp-server --template=mcp-server

# RAG template (uses built-in vector store)
forge init my-rag --template=rag

# MCP client template (connects to external MCP servers)
forge init my-client --template=mcp-client
```

Then:

```bash
cd my-agent
forge run agent.ts    # run once
forge dev agent.ts    # hot-reload on save
```

---

## Architecture

```
┌─────────────────────────────────────────────────────────────────┐
│ cmd/forge/         CLI dispatcher (init/run/dev/version)        │
│   main.go                                                        │
│   init.go          4 embedded templates (agent/mcp-server/rag/  │
│                    mcp-client)                                   │
└──────────────────────────────────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────┐
│ pkg/runtime/       High-level Agent type                        │
│   agent.go          Load/Run/WatchHotReload + builtins           │
│   ts.go             TypeScript → JS via esbuild (api.Transform)  │
│   console_test.go   Tests for console_log builtin                │
└──────────────────────────────────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────┐
│ pkg/quickjs/       cgo bindings to libquickjs.a                 │
│   binding.go        Runtime, Value, EvalString, RegisterFunc     │
│   callback_export.go  Go↔JS trampoline (Task 1)                  │
│   remutex.go         Re-entrant lock for callback dispatch      │
│   interrupt.go       --timeout / --max-memory enforcement        │
│   stub.go            No-cgo fallback (init/version only)         │
│   binding_test.go    Trampoline + binding tests                  │
└──────────────────────────────────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────┐
│ pkg/mcp/           Native MCP client (JSON-RPC 2.0 over stdio)  │
│   client.go         Connect/ListTools/CallTool/Close            │
│   jsonrpc.go        Background reader, id dispatch               │
│   client_test.go    8 tests with helper-process pattern          │
└──────────────────────────────────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────┐
│ pkg/vector/        Built-in vector store (SQLite + sqlite-vec)  │
│   store.go          Open/Add/Search/Close                        │
│   (vendored vec0/)  sqlite-vec extension                         │
└──────────────────────────────────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────┐
│ deps/quickjs/      Cloned by `make deps` / `.\build.ps1 deps`   │
│                    Builds libquickjs.a (~1.2 MB)                 │
└──────────────────────────────────────────────────────────────────┘
```

---

## Benchmarks (Phase 1 measured)

| Metric | Forge v0.0.2 | Python+LangChain baseline | Notes |
|---|---|---|---|
| Cold start (`forge version`) | **~2 ms** | ~1.8 s | 900× faster |
| HMR (save .ts → effect) | **~50 ms** | 200-800 ms (Next.js) | 4-16× faster |
| RSS memory (100 turns) | **~30 MB** | 250-400 MB | 8-13× smaller |
| Binary size (Windows, cgo build) | **31.8 MB** | 800-1.500 MB (Docker) | < 35 MB target met |
| Vector store p99 (10k vecs) | **< 10 ms** | n/a | Within target |
| Vector store p99 (100k vecs) | **1.27 s** | ~50 ms (Pinecone) | Below target — no ANN index yet |
| MCP cold connect | **1.5 s** | n/a | Within target |

> The ~5 MB binary figure was measured before esbuild and
> sqlite-vec were linked into the prototype; the row above re-measures the
> current `v0.0.2` Windows build.

**Honest claim:** Forge is 100-1000× faster than Python+LangChain on
cold start, similar or slower on vector search at 100k scale (until an
ANN index lands), and offers a fundamentally simpler deployment
story (single binary vs 9 dependencies + 3 SaaS).

---

## Project structure

```
forge-agent/
├── README.md                  # You are here (public-facing)
├── LESSONS_LEARNED.md         # Engineering story (bugs + decisions)
├── LICENSE                    # MIT
├── Makefile                   # macOS/Linux/Git-Bash build
├── build.ps1                  # Windows PowerShell build
├── go.mod / go.sum
├── cmd/forge/                 # CLI entrypoint + templates
│   ├── main.go                # Dispatcher: init/run/dev/version
│   └── init.go                # 4 embedded project templates
├── pkg/quickjs/               # cgo bindings to QuickJS
│   ├── binding.go             # Runtime, Value, EvalString, RegisterFunc
│   ├── callback_export.go     # Go <-> JS callback trampoline
│   ├── interrupt_export.go    # --timeout / --max-memory enforcement
│   ├── remutex.go             # Re-entrant lock for callback dispatch
│   └── stub.go                # No-cgo fallback (init/version only)
├── pkg/runtime/               # High-level Agent type
│   ├── agent.go               # Load/Run/WatchHotReload + builtins
│   └── ts.go                  # TypeScript -> JS via esbuild
├── pkg/mcp/                   # Native MCP client (JSON-RPC 2.0 over stdio)
│   ├── client.go              # Connect/ListTools/CallTool/Close
│   └── jsonrpc.go             # Background reader + request dispatch
├── pkg/vector/                # Built-in vector store (SQLite + sqlite-vec)
│   ├── store.go               # Open/Add/Search/Close
│   └── vec0/                  # Vendored sqlite-vec extension
├── deps/quickjs/              # Cloned during `make deps` (gitignored)
└── examples/
    └── hello.ts               # Example agent
```

---

## Documentation

- [Lessons learned — engineering journal](./LESSONS_LEARNED.md)

---

## Future work (might do, no commitments)

These are interesting next steps, not commitments. As a side project,
this evolves when I have time:

- HNSW index for vector store (currently brute-force scan)
- Async MCP callback path (currently synchronous)
- Binary quantization for vector store size reduction
- LLM router (currently agents stub the LLM call)
- Eval framework built-in
- Sandbox (seccomp + namespaces for production)
- Single-binary deploy via `forge deploy`

If any of these interest you, open an issue or PR. Welcoming
contributions.

---

## Contributing

This is a personal project, but **contributions are welcome**:

- Open issues for bugs, feature requests, or questions
- PRs accepted for any of the "Future work" items above
- For design questions, open a Discussion thread first

Code style:
- `gofmt -w` is source of truth
- Wrap errors with `fmt.Errorf("forge: X: %w", err)`
- Public types start with capital (Runtime, Agent, Value)
- Keep cgo boundaries thin: JS values are freed by the Go caller

License: MIT (see `LICENSE`).

---

## License

Forge is released under the **MIT License** — see [LICENSE](./LICENSE).

Third-party components keep their original licenses:

- QuickJS (fetched at build time into `deps/quickjs/`): **MIT** (copyright Fabrice Bellard)
- sqlite-vec (vendored in `pkg/vector/vec0/`): **MIT** (copyright Alex Garcia)

---

## Acknowledgments

Forge stands on the shoulders of:

- [QuickJS](https://bellard.org/quickjs/) — Fabrice Bellard's JavaScript engine
- [sqlite-vec](https://github.com/asg017/sqlite-vec) — Alex Garcia's SQLite vector extension
- [esbuild](https://esbuild.github.io/) — Evan Wallace's TypeScript transform
- [fsnotify](https://github.com/fsnotify/fsnotify) — cross-platform file watcher
- [Bun](https://bun.sh/) — Jarred Sumner's runtime that inspired the architecture
- [MCP](https://modelcontextprotocol.io/) — Anthropic's protocol that makes agent tool-calling standard

This project would not exist without their work.

