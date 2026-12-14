# Security Policy

Security policy and vulnerability reporting for the **Forge** agent runtime.

> **Security status.** Forge is an open-source side project at
> `v0.0.2-prototype`. It is **not production-ready**. Security support is
> provided on a best-effort basis with no formal SLA, warranty, or guarantee.

---

## Reporting a Vulnerability

We appreciate responsible disclosure. Please **do not** open a public issue
for a potential security vulnerability. Instead, report it privately through
**GitHub Private Vulnerability Reporting** (the `Security` tab of the
repository):

> https://github.com/LeonardoSilva-10/forge-agent/security/advisories

### What to include

A good report helps us triage faster:

- Repo commit / `forge version` output
- Operating system and architecture (macOS / Linux / Windows)
- The exact command and agent code needed to reproduce
- Expected vs. observed behavior
- Your assessment of the security impact (severity, who is affected, what an
  attacker gains)

### What to expect

- **Acknowledgment** within ~5 business days.
- A follow-up when the issue is triaged (confirmed, reproducible, priority).
- **Coordinated disclosure.** We aim to send the public advisory within 90
  days of confirmation, matching the fix release. We ask that you keep the
  issue private until then.

If a vulnerability is reported that we cannot reproduce or that falls outside
the supported scope (below), we will still respond and explain why.

---

## Supported scope

| Component | Support |
|---|---|
| Latest `main` build (`CGO_ENABLED=1`) | Supported |
| Latest tagged release | Supported |
| `CGO_ENABLED=0` builds | Bug reports welcome; engine features are not available (see README) |
| Older/unreleased versions | Best-effort only |

Because Forge has not shipped a stable release, there is **no security
support matrix of maintained versions yet**. Any issue affecting the tested
`main` state is in scope.

---

## Security model

Forge's security relies on a few explicit boundaries.

### Agent code is isolated from the host

Agent code (`.ts` / `.js`) runs inside **QuickJS** — a small, embeddable JS
engine — with **no host capabilities exposed**:

- No filesystem access
- No network access
- No process / child-process access
- No shared memory, native modules, or dynamic linking

The only surface exposed to agent code is the documented builtin API
(`console_log`, `forge_mcp_*`, `forge_vector_*`). TypeScript is transpiled by
esbuild's Go API before evaluation; it is **not** type-checked at runtime.

### Resource limits are enforced

`--timeout` and `--max-memory` are enforced by a QuickJS interrupt handler and
a heap cap (`pkg/quickjs/interrupt.go`). Tight loops like `while (true) {}`
are aborted instead of hanging the host. These limits are per-run and are the
primary defense against accidental (or malicious) CPU/memory exhaustion by
agent code.

### Trusted host, untrusted extensions

The **binary and the CLI are the trust anchor**. Everything the user
voluntarily passes to Forge extends the attack surface:

- **MCP servers** (`forge init --template=mcp-server|mcp-client`) are external
  processes spawned over stdio. They run with the invoking user's permissions,
  and malicious servers could misbehave (e.g., via prompt injection). Forge
  currently trusts the configured MCP server.
- **Vector store** files are local SQLite databases (`*.sqlite`); treat
  untrusted `.sqlite` files as untrusted input.
- **Loaded agent files** are code, not data. Running an agent is equivalent to
  running a script from that author.

### Build and supply chain

- `deps/quickjs/` is fetched at build time from a **pinned commit**
  (`make deps` / `build.ps1 deps`).
- `sqlite-vec` is vendored into `pkg/vector/vec0/` and reviewed at version-up.
- Go module checksums are enforced through `go.sum`.
- CI builds use `-trimpath`.

---

## Known limitations (not bugs)

The following are documented weaknesses today. They are acknowledged in the
README and tracked as future work; you do not need to report them as security
bugs:

- **No OS-level sandbox.** QuickJS isolates agent code, but there is no
  seccomp / namespaces isolation between the binary and the OS. `forge run` on
  untrusted agents is not a hardened sandbox.
- **Synchronous MCP callbacks.** Tool calls from a server block the agent
  loop; a hung malicious server can stall the whole run (self-DoS).
- **Unsigned Windows binaries.** Builds are not Authenticode-signed; Smart App
  Control / Defender may flag or block `forge.exe`.
- **cgo dependency.** The engine links QuickJS via cgo; a native toolchain is
  a build-time requirement and part of the trusted base.
- **No runtime type-checking of TypeScript.** esbuild performs a transpile,
  not a type-check; type assertions must not be treated as security checks.

---

## Security checks in CI

The GitHub Actions workflow (`linux-cgo`, `windows-nocgo`) currently runs:

- `go vet ./...`
- `gofmt` consistency check
- `go test ./...` (unit + integration)
- `go build -trimpath` (proves hermetic, debug-path-free builds)

Not yet in CI (roadmap):

- `govulncheck` / dependency vulnerability scanning
- SAST (static analysis), fuzzing
- Reproducible builds verification

---

## No bug bounty

This is a personal, unpaid side project — there is **no bug bounty program**
and no payment is offered for findings. By reporting responsibly you help the
whole community; we are happy to add a **public credit / acknowledgment** in
the advisory for valid, novel reports (unless you prefer to stay anonymous).

Thank you for helping keep Forge safer.
