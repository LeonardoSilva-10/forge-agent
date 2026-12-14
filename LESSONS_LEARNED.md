# Lessons Learned — Building Forge in 30 Days

> A personal engineering journal from building Forge, a Go runtime for
> AI agents. Open source at https://github.com/LeonardoSilva-10/forge-agent.

## The project

Forge is a single-binary runtime for AI agents written in Go. It
embeds QuickJS (~700KB JavaScript engine) via cgo, ships a native MCP
client, and has a built-in vector store (SQLite + sqlite-vec).

The goal was to learn and demonstrate:
- Embedding C libraries in Go via cgo
- Cross-platform build tooling (macOS, Linux, Windows)
- The MCP protocol and its ecosystem
- Honest engineering in public

## What I built

30 days, ~2k lines of Go, 4 templates, native MCP client, vector
store with vendored sqlite-vec, callback trampoline for Go↔JS.

Honest scope: this is a prototype. Not production-ready, and not a
company. The point was the journey, not the destination.

## The 7 most interesting bugs I hit

### Bug 1: QuickJS stack watermark is goroutine-unsafe (HARD)

**Symptom:** `TestConcurrentEvaluations` failed with
`SyntaxError: stack overflow` when running JS_Eval from 8 goroutines
simultaneously.

**Root cause:** QuickJS captures the C stack pointer at runtime
creation (`JS_NewRuntime`) and stores it as a watermark. Every
subsequent JS call compares the current stack pointer against this
watermark to detect stack overflow. But Go goroutines have their own
stacks that grow/move independently of the C stack. The watermark
captured at runtime creation points to a stack address that may no
longer be valid.

**Fix:** Added `qjs_update_stack_top` and `refreshStackTopLocked()`,
called on the **outermost** entry into JS (EvalString, Value.Call,
SetMaxStackSize). The watermark is refreshed to the current goroutine's
stack pointer before any JS execution.

**Why this matters:** This affects ANY Go project embedding QuickJS
via cgo with goroutines. The bug is silent — works in single-threaded
testing, breaks randomly under concurrent load. Should be contributed
upstream to QuickJS or documented as a known cgo+goroutines caveat.

### Bug 2: Whitepaper perf targets were arithmetically impossible (EMBARRASSING)

**Symptom:** Vector store benchmark hit 592MB for 100k vectors at 1536
dim. Whitepaper target was <80MB.

**Root cause:** I wrote the whitepaper target without doing the math.
100k × 1536 × 4 bytes = 614MB. 80MB would require 800 bytes per row.
Raw float32 storage is 6KB per row. The target was impossible by 7.4×.

**Fix:** Published the corrected numbers publicly BEFORE posting
publicly. The 5ms p99 query target was also impossible (brute-force
scan of 100k vectors in 5ms = 50µs per vector, not feasible without
ANN index).

**Lesson:** Always do the arithmetic before publishing perf targets.
And always publish an errata when you discover you were wrong — the
audience finds out either way, but the errata shows discipline.

### Bug 3: sqlite-vec default chunk_size was killing insert throughput (SUBTLE)

**Symptom:** 100k vector inserts taking 180 seconds. Target was <8s.

**Root cause:** sqlite-vec's vec0 virtual table defaults to
`chunk_size=1024`, meaning it rewrites the entire chunk blob on every
insert. Each chunk holds ~1024 vectors. So each insert rewrites
6MB of I/O for a 6KB vector.

**Fix:** Set `chunk_size=256` in the DDL. Same total capacity,
4× smaller chunks, 6× faster inserts. Measured: 180s → 30.4s.

**Also fixed in same area:**
- Dropped `AUTOINCREMENT` on `documents` table (eliminated per-row
  `sqlite_sequence` writes): 40.3s → 30.4s
- Rewrote KNN `MATCH … AND k = ?` query: was on a joined SELECT,
  but SQLite only converts to KNN scan when vec0 is NOT joined in
  the same SELECT. Rewrote as subquery + join: now uses the ANN index.

### Bug 4: PowerShell 5.1 reads UTF-8 files as ANSI (SILENT KILLER)

**Symptom:** `build.ps1` failed to parse. Error pointed to a string
literal that looked fine in the editor.

**Root cause:** PowerShell 5.1 (default on Windows 10/11) reads files
as ANSI unless explicitly told otherwise. My `build.ps1` contained
em-dashes (`—`, U+2014) in comments. PowerShell read them as `â€"`
(three ANSI chars), and one of those chars was `"` (U+201D right
double quote) — which PowerShell treats as a **string delimiter**.
The whole script became syntactically invalid.

**Fix:** Replaced all 18 em-dash occurrences with regular hyphens.
Also: when reading files in PowerShell 5.1, always use
`-Encoding UTF8`. When writing, use `UTF8Encoding($false)` (no BOM).

**Why this matters:** This bug class affects ANY Go project that
distributes PowerShell scripts to Windows users. Silent, hard to
diagnose, easy to fix once you know.

### Bug 5: forge init rejected nested paths (UX)

**Symptom:** `forge init scratch/test-mcp-client` failed with
"directory already exists" or similar.

**Root cause:** My `isValidProjectName` function rejected paths with
slashes. The init command only accepted single-component names like
`my-agent`, not `scratch/my-agent`.

**Fix:** Added `projectPath()` helper that accepts nested paths,
derives the project name from the last component, and rejects `..`
components for safety.

### Bug 6: fsnotify didn't trigger on sed -i (CROSS-PLATFORM)

**Symptom:** HMR (hot module replacement) didn't fire when editing
files with `sed -i`.

**Root cause:** `sed -i` creates a temp file and renames it to the
target. fsnotify sees this as a Create event on the new file, not a
Write event on the watched file.

**Fix:** Already handled in the watcher code — it listens for both
Write and Create events. But on Windows, PowerShell's
`(Get-Content f) -replace ... | Set-Content f` has the same issue
(atomic replace via rename). Solution: use direct file writes, not
in-place editors, when testing HMR.

### Bug 7: Windows Smart App Control blocks unsigned binaries (DISTRIBUTION)

**Symptom:** `bin\forge.exe` refuses to run on Windows 11 with
"this app can't run on your PC" error.

**Root cause:** Windows 11 Smart App Control (SAC) blocks any binary
not signed by a trusted publisher. Go binaries built locally are
unsigned by default.

**Fix (workaround):** Disable SAC in Windows Settings (not ideal for
end users). Real fix: Authenticode signing with EV cert (~$300/yr),
or alternative distribution via Docker, winget, or Chocolatey.

**Why this matters:** Any Windows dev tool faces this. Document the
workaround clearly in the README. Plan for signing before v1.0.

## Engineering decisions I'm proud of

### Decision 1: Used Go instead of Zig/Rust

Bun uses Zig. Deno uses Rust. I chose Go for Forge.

Trade-off: Go has GC pauses (1-5ms), no fine memory control, no JIT.
For AI agent workloads, this is fine — LLM calls dominate latency
(50-2000ms), so GC pauses are noise.

Benefits: goroutines for IO-dense workloads, fast compile times,
single-binary cross-compile, lower learning curve for contributors.
A senior Go dev can contribute to Forge in hours; contributing to
Bun requires Zig expertise.

### Decision 2: Used QuickJS instead of V8

V8 is faster (JIT), but: 30MB binary vs 700KB. Complex embedding
(~10k lines of glue code). Non-deterministic perf (JIT warmup)
breaks eval reproducibility.

QuickJS: 700KB, ~1k lines of glue, deterministic perf (no JIT).
For agents where LLM latency dominates, QuickJS is the right trade.

### Decision 3: sqlite-vec instead of dedicated vector DB

Pinecone/Qdrant/Chroma are external SaaS or separate servers. They
add operational complexity. sqlite-vec embeds in the same SQLite
database as metadata — ACID transactions for free.

Trade-off: doesn't scale to 100k+ vectors at production perf
(brute-force scan). But for ≤10k vectors, it's perfect — and that
covers most agent use cases.

### Decision 4: Published errata before public launch

Could have hidden the wrong perf targets. Would have been caught by
HN commenters within hours. Instead, published an errata with the
corrected numbers first.

This shows engineering discipline.

## What I'd do differently

1. **Do the arithmetic before publishing perf targets.** Took 30
   seconds of math to discover 80MB was impossible. Should have done
   it before writing the whitepaper.

2. **Test cross-platform from day 1.** I developed on Linux, then
   ported to Windows. Em-dash bug, Smart App Control, encoding issues
   — all caught late. Should have developed on both platforms in
   parallel from the start.

3. **Use a TS parser from day 1, not a regex stripper.** I wrote a
   crude TypeScript stripper in agent.go. It worked but was fragile.
   Replaced with esbuild's Go API later. Should have used esbuild
   from the start.

4. **Set up GitHub Actions from day 1.** Cross-platform CI would
   have caught the PowerShell encoding bug and the Smart App Control
   issue before they cost me a day each.

## What's next

Open source under MIT. Welcoming contributions. Future work I might
do (no commitments — this is a side project):

- HNSW index for vector store (real ANN, not brute-force)
- Async MCP callback path
- Binary quantization for vector store size reduction
- LLM router (currently agents stub the LLM call)
- Eval framework built-in

If you want to collaborate, open an issue or PR at
https://github.com/LeonardoSilva-10/forge-agent.
