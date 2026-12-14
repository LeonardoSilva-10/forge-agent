// Package runtime is the high-level Forge agent runtime: it composes the
// QuickJS engine with hot-reload. It currently exposes a minimal Agent type
// that loads a TypeScript/JavaScript file and runs it under QuickJS.
package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/leonardosilva-10/forge-agent/pkg/mcp"
	"github.com/leonardosilva-10/forge-agent/pkg/quickjs"
	"github.com/leonardosilva-10/forge-agent/pkg/vector"
)

// ErrAgentClosed is returned when an operation is attempted after Close.
var ErrAgentClosed = errors.New("forge: agent closed")

// reloadDebounce collapses the burst of write events emitted by editors on a
// single save (write, chmod, rename, create) into one reload.
const reloadDebounce = 50 * time.Millisecond

// MCP timeouts. Tool calls run synchronously inside a JS callback, so neither
// the JS deadline nor the interrupt handler can stop a hung server; the
// context is the only thing that gets control back to the agent.
const (
	mcpConnectTimeout = 60 * time.Second
	mcpCallTimeout    = 30 * time.Second
)

// Agent represents one loaded agent definition.
type Agent struct {
	mu        sync.Mutex
	rt        *quickjs.Runtime
	path      string
	source    []byte
	watcher   *fsnotify.Watcher
	closed    bool
	closeOnce sync.Once
	stopCh    chan struct{}
	timeout   time.Duration
	memLimit  int64

	// out buffers console_log output. Each line is a syscall on an unbuffered
	// os.Stdout, which dominates the cost of a JS loop that logs in a tight
	// loop (10k lines went from ~200ms to a few ms). Flushed after every run.
	out *bufio.Writer

	// MCP client handles. JS sees an integer handle; the Go side owns the
	// subprocess. Handles are reset on reload and closed with the Agent.
	mcpMu      sync.Mutex
	mcpNext    int
	mcpClients map[int]*mcp.Client

	// Vector store handles, same model as MCP: JS sees an integer, Go owns the
	// *vector.Store. Unlike MCP clients the stores survive a hot-reload (they
	// are just files), and a second open of the same path+dim reuses the
	// existing handle instead of leaking a connection per save.
	vecMu      sync.Mutex
	vecNext    int
	vecStores  map[int]*vector.Store
	vecHandles map[string]int
}

// Load reads a .ts/.js file and creates an Agent. TypeScript is transpiled
// with esbuild when the file is evaluated.
func Load(path string) (*Agent, error) {
	// Normalize to an absolute path so fsnotify event names compare equal.
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	absPath = filepath.Clean(absPath)

	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("forge: cannot read %s: %w", absPath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("forge: %s is a directory, expected a .ts or .js file", absPath)
	}
	src, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("forge: cannot read %s: %w", absPath, err)
	}
	rt, err := quickjs.NewRuntime()
	if err != nil {
		return nil, fmt.Errorf("forge: quickjs init: %w", err)
	}
	a := &Agent{
		rt:         rt,
		path:       absPath,
		source:     src,
		stopCh:     make(chan struct{}),
		out:        bufio.NewWriterSize(os.Stdout, 64*1024),
		mcpClients: make(map[int]*mcp.Client),
		vecStores:  make(map[int]*vector.Store),
		vecHandles: make(map[string]int),
	}
	a.registerBuiltins()
	return a, nil
}

// Path returns the absolute path of the loaded agent file.
func (a *Agent) Path() string { return a.path }

// SetTimeout bounds how long a single Run may execute. A value <= 0 disables
// the limit. The timeout is enforced by the QuickJS interrupt handler, so
// even `while (true) {}` returns control to the host.
func (a *Agent) SetTimeout(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.timeout = d
}

// SetMemoryLimit caps the QuickJS heap (in bytes) for the current engine and
// every engine created by hot-reload. A value <= 0 keeps the default.
func (a *Agent) SetMemoryLimit(bytes int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.memLimit = bytes
	if a.rt != nil && bytes > 0 {
		a.rt.SetMemoryLimit(bytes)
	}
}

// JSONStringify serializes v with the agent's own JSON.stringify, which makes
// object results readable on the CLI. The value must belong to this agent.
func (a *Agent) JSONStringify(v quickjs.Value) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.rt == nil {
		return "", ErrAgentClosed
	}
	global := a.rt.Global()
	defer global.Free()
	jsonObj := global.GetProp("JSON")
	defer jsonObj.Free()
	fn := jsonObj.GetProp("stringify")
	defer fn.Free()
	if fn.IsUndefined() {
		return "", errors.New("forge: JSON.stringify is unavailable")
	}
	out := fn.Call(v)
	defer out.Free()
	if out.IsUndefined() {
		return "", errors.New("forge: value is not JSON-serializable")
	}
	return out.ToString(), nil
}

// Run executes the agent once and returns the top-level result.
func (a *Agent) Run() (quickjs.Value, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.runLocked()
}

// runLocked executes the current source. The caller must hold a.mu.
func (a *Agent) runLocked() (quickjs.Value, error) {
	if a.closed {
		return quickjs.Value{}, ErrAgentClosed
	}
	if a.rt == nil {
		return quickjs.Value{}, errors.New("forge: no engine available")
	}
	// console_log writes through a buffer; flush even when the script throws.
	defer a.flushOutput()

	code := string(a.source)
	if NeedsTransform(a.path) {
		transformed, err := TransformTypeScript(a.path, code)
		if err != nil {
			return quickjs.Value{}, err
		}
		code = transformed
	}

	if a.timeout > 0 {
		a.rt.SetDeadline(time.Now().Add(a.timeout))
		defer a.rt.ClearDeadline()
	}

	val, err := a.rt.EvalString(code, a.path, quickjs.EvalTypeGlobal)
	if err != nil {
		if a.timeout > 0 && strings.Contains(err.Error(), "interrupted") {
			return quickjs.Value{}, fmt.Errorf(
				"forge: execution exceeded the %s timeout (infinite loop or blocking code?)", a.timeout)
		}
		return quickjs.Value{}, fmt.Errorf("forge: eval: %w", err)
	}
	return val, nil
}

// WatchHotReload starts a goroutine that watches the agent file for changes
// and re-runs it on every save. It returns immediately; the watcher lives
// until Close is called. The value passed to onReload is freed by the runtime
// right after onReload returns, so callers must not retain it.
func (a *Agent) WatchHotReload(onReload func(result quickjs.Value, err error)) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrAgentClosed
	}
	if a.watcher != nil {
		a.mu.Unlock()
		return errors.New("forge: hot-reload is already watching this agent")
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		a.mu.Unlock()
		return fmt.Errorf("forge: fsnotify: %w", err)
	}
	// Watch the directory (not the file) so editors that save by renaming a
	// temporary file over the target do not detach the watch.
	dir := filepath.Dir(a.path)
	if err := w.Add(dir); err != nil {
		_ = w.Close()
		a.mu.Unlock()
		return fmt.Errorf("forge: watch %s: %w", dir, err)
	}
	a.watcher = w
	a.mu.Unlock()

	go a.watchLoop(w, onReload)
	return nil
}

// watchLoop debounces filesystem events and triggers reloads.
func (a *Agent) watchLoop(w *fsnotify.Watcher, onReload func(quickjs.Value, error)) {
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-a.stopCh:
			return
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if !sameFilePath(ev.Name, a.path) {
				continue
			}
			// Create covers "save as rename", Write covers in-place saves and
			// Rename covers editors that move the file before writing it.
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			if timer != nil {
				timer.Stop()
			}
			timer = time.NewTimer(reloadDebounce)
			timerC = timer.C
		case <-timerC:
			timerC = nil
			a.reloadSafely(onReload)
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
		}
	}
}

// reloadSafely re-reads the file, swaps the engine and re-runs the agent,
// converting a panic into an error instead of killing the watcher goroutine.
func (a *Agent) reloadSafely(onReload func(quickjs.Value, error)) {
	defer func() {
		if rec := recover(); rec != nil {
			if onReload != nil {
				onReload(quickjs.Value{}, fmt.Errorf("forge: panic during reload: %v", rec))
			}
		}
	}()
	val, err := a.reload()
	if onReload != nil {
		onReload(val, err)
	}
	// The callback received the value; release it now to avoid leaking a
	// JSValue on every save.
	val.Free()
}

// reload reads the file again and executes it on a fresh QuickJS runtime, so
// globals and heap state from the previous version do not leak into the next.
func (a *Agent) reload() (quickjs.Value, error) {
	src, err := os.ReadFile(a.path)
	if err != nil {
		return quickjs.Value{}, fmt.Errorf("forge: reload: %w", err)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return quickjs.Value{}, ErrAgentClosed
	}
	a.source = src

	// MCP servers belong to the previous execution: their handles are gone
	// from the JS side, so shut them down before swapping the engine.
	a.closeMCPClients()

	if a.rt != nil {
		a.rt.Close()
		a.rt = nil
	}
	rt, err := quickjs.NewRuntime()
	if err != nil {
		return quickjs.Value{}, fmt.Errorf("forge: quickjs init: %w", err)
	}
	a.rt = rt
	if a.memLimit > 0 {
		a.rt.SetMemoryLimit(a.memLimit)
	}
	a.registerBuiltins()

	return a.runLocked()
}

// Close releases all runtime resources and stops the hot-reload watcher.
// It is safe to call multiple times.
func (a *Agent) Close() {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		close(a.stopCh)
		a.flushOutput()
		w := a.watcher
		a.watcher = nil
		rt := a.rt
		a.rt = nil
		a.mu.Unlock()

		if w != nil {
			_ = w.Close()
		}
		// MCP subprocesses are not owned by QuickJS: they outlive a runtime
		// close unless we stop them explicitly.
		a.closeMCPClients()
		// Vector stores are files, but their database handles are ours.
		a.closeVectorStores()
		if rt != nil {
			rt.Close()
		}
	})
}

// registerBuiltins installs the host functions exposed to agent code.
//
// Agents use JSON.stringify(...) as their last expression for structured
// output, so console_log only has to render scalars; anything else is
// converted with the JS ToString algorithm. The forge_mcp_* functions are
// thin wrappers over pkg/mcp: connect returns an integer handle, list/call
// take that handle.
func (a *Agent) registerBuiltins() {
	builtins := []struct {
		name string
		fn   func([]quickjs.Value) quickjs.Value
	}{
		{"console_log", a.consoleLog},
		{"forge_mcp_connect", a.mcpConnect},
		{"forge_mcp_list_tools", a.mcpListTools},
		{"forge_mcp_call_tool", a.mcpCallTool},
		{"forge_vector_open", a.vectorOpen},
		{"forge_vector_add", a.vectorAdd},
		{"forge_vector_search", a.vectorSearch},
	}
	for _, b := range builtins {
		if err := a.rt.RegisterFunc(b.name, b.fn); err != nil {
			// Builtins are best-effort: a registration failure must not prevent
			// the agent from running, but it must be visible.
			fmt.Fprintf(os.Stderr, "forge: register %s: %v\n", b.name, err)
		}
	}
}

// mcpConnect implements forge_mcp_connect(command, args...).
//
// It spawns the MCP server, performs the handshake and stores the client under
// a small integer handle. Errors are reported on stderr and undefined is
// returned, so JS can test for `handle === undefined`.
func (a *Agent) mcpConnect(args []quickjs.Value) quickjs.Value {
	if len(args) < 1 || !args[0].IsString() || args[0].String() == "" {
		fmt.Fprintln(os.Stderr, "forge: forge_mcp_connect requires a command")
		return a.rt.NewUndefined()
	}
	command := args[0].String()
	commandArgs := make([]string, 0, len(args)-1)
	for _, arg := range args[1:] {
		commandArgs = append(commandArgs, arg.ToString())
	}

	ctx, cancel := context.WithTimeout(context.Background(), mcpConnectTimeout)
	defer cancel()
	client, err := mcp.Connect(ctx, command, commandArgs...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: %v\n", err)
		return a.rt.NewUndefined()
	}

	a.mcpMu.Lock()
	if a.mcpClients == nil {
		a.mcpClients = make(map[int]*mcp.Client)
	}
	handle := a.mcpNext
	a.mcpNext++
	a.mcpClients[handle] = client
	a.mcpMu.Unlock()

	return a.rt.NewFloat64(float64(handle))
}

// mcpListTools implements forge_mcp_list_tools(handle) → JSON string.
func (a *Agent) mcpListTools(args []quickjs.Value) quickjs.Value {
	client := a.mcpClientFor(args)
	if client == nil {
		return a.rt.NewUndefined()
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpCallTimeout)
	defer cancel()
	tools, err := client.ListTools(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: %v\n", err)
		return a.rt.NewUndefined()
	}
	data, err := json.Marshal(tools)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: mcp: marshal tools: %v\n", err)
		return a.rt.NewUndefined()
	}
	return a.rt.NewString(string(data))
}

// mcpCallTool implements forge_mcp_call_tool(handle, name, argsJSON).
func (a *Agent) mcpCallTool(args []quickjs.Value) quickjs.Value {
	if len(args) < 2 || !args[1].IsString() {
		fmt.Fprintln(os.Stderr, "forge: forge_mcp_call_tool requires (handle, name, argsJSON)")
		return a.rt.NewUndefined()
	}
	client := a.mcpClientFor(args)
	if client == nil {
		return a.rt.NewUndefined()
	}
	name := args[1].String()

	// The third argument is a JSON object string. Missing/empty means "{}".
	toolArgs := map[string]any{}
	if len(args) >= 3 && !args[2].IsUndefined() {
		raw := args[2].String()
		if strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &toolArgs); err != nil {
				fmt.Fprintf(os.Stderr, "forge: forge_mcp_call_tool: invalid args JSON: %v\n", err)
				return a.rt.NewUndefined()
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), mcpCallTimeout)
	defer cancel()
	result, err := client.CallTool(ctx, name, toolArgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: %v\n", err)
		return a.rt.NewUndefined()
	}
	if s, ok := result.(string); ok {
		return a.rt.NewString(s)
	}
	data, err := json.Marshal(result)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: mcp: marshal result: %v\n", err)
		return a.rt.NewUndefined()
	}
	return a.rt.NewString(string(data))
}

// mcpClientFor resolves the integer handle in args[0] to a live client.
func (a *Agent) mcpClientFor(args []quickjs.Value) *mcp.Client {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "forge: MCP call requires a connection handle")
		return nil
	}
	f, ok := args[0].Float64()
	if !ok {
		fmt.Fprintln(os.Stderr, "forge: MCP connection handle must be a number")
		return nil
	}
	handle := int(f)
	a.mcpMu.Lock()
	client := a.mcpClients[handle]
	a.mcpMu.Unlock()
	if client == nil {
		fmt.Fprintf(os.Stderr, "forge: unknown MCP connection handle %d\n", handle)
	}
	return client
}

// closeMCPClients shuts down every MCP subprocess and forgets the handles.
// The caller must not hold a.mcpMu.
func (a *Agent) closeMCPClients() {
	a.mcpMu.Lock()
	clients := a.mcpClients
	a.mcpClients = make(map[int]*mcp.Client)
	a.mcpNext = 0
	a.mcpMu.Unlock()

	for _, c := range clients {
		_ = c.Close()
	}
}

// vectorOpen implements forge_vector_open(path, dim) → integer handle.
//
// Reopening the same file with the same dimension returns the existing handle:
// a hot-reload re-runs the whole script, and without this every save would
// open another SQLite connection to the same database.
func (a *Agent) vectorOpen(args []quickjs.Value) quickjs.Value {
	if len(args) < 2 || !args[0].IsString() || args[0].String() == "" {
		fmt.Fprintln(os.Stderr, "forge: forge_vector_open requires (path, dim)")
		return a.rt.NewUndefined()
	}
	dims, ok := args[1].Float64()
	if !ok || dims <= 0 {
		fmt.Fprintln(os.Stderr, "forge: forge_vector_open: dim must be a positive number")
		return a.rt.NewUndefined()
	}
	dim := int(dims)
	// Relative paths resolve against the agent file's directory, not the
	// process working directory: `forge run some/dir/agent.ts` keeps
	// `.forge/vector.sqlite` next to the agent, wherever it is invoked from.
	path := args[0].String()
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(a.path), path)
	}
	key := path
	if abs, err := filepath.Abs(path); err == nil {
		key = abs
	}
	key = fmt.Sprintf("%s|%d", key, dim)

	a.vecMu.Lock()
	defer a.vecMu.Unlock()
	if a.vecStores == nil {
		a.vecStores = make(map[int]*vector.Store)
		a.vecHandles = make(map[string]int)
	}
	if handle, ok := a.vecHandles[key]; ok {
		return a.rt.NewFloat64(float64(handle))
	}
	store, err := vector.Open(path, dim)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: %v\n", err)
		return a.rt.NewUndefined()
	}
	handle := a.vecNext
	a.vecNext++
	a.vecStores[handle] = store
	a.vecHandles[key] = handle
	return a.rt.NewFloat64(float64(handle))
}

// vectorAdd implements forge_vector_add(handle, vectorJSON, metadataJSON) →
// row id. The vector is a JSON array of numbers (JSON has no float32 type, so
// agents pass JSON.stringify(Array.from(...))).
func (a *Agent) vectorAdd(args []quickjs.Value) quickjs.Value {
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "forge: forge_vector_add requires (handle, vectorJSON, metadataJSON)")
		return a.rt.NewUndefined()
	}
	store := a.vectorStoreFor(args)
	if store == nil {
		return a.rt.NewUndefined()
	}
	var embedding []float32
	if err := json.Unmarshal([]byte(args[1].String()), &embedding); err != nil {
		fmt.Fprintf(os.Stderr, "forge: forge_vector_add: invalid vector JSON: %v\n", err)
		return a.rt.NewUndefined()
	}
	metadata := map[string]any{}
	if raw := strings.TrimSpace(args[2].String()); raw != "" {
		if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
			fmt.Fprintf(os.Stderr, "forge: forge_vector_add: invalid metadata JSON: %v\n", err)
			return a.rt.NewUndefined()
		}
	}
	id, err := store.Add(embedding, metadata)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: %v\n", err)
		return a.rt.NewUndefined()
	}
	return a.rt.NewFloat64(float64(id))
}

// vectorSearch implements forge_vector_search(handle, vectorJSON, k) → a JSON
// string with the top-k neighbours, closest first.
func (a *Agent) vectorSearch(args []quickjs.Value) quickjs.Value {
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "forge: forge_vector_search requires (handle, vectorJSON, k)")
		return a.rt.NewUndefined()
	}
	store := a.vectorStoreFor(args)
	if store == nil {
		return a.rt.NewUndefined()
	}
	var query []float32
	if err := json.Unmarshal([]byte(args[1].String()), &query); err != nil {
		fmt.Fprintf(os.Stderr, "forge: forge_vector_search: invalid vector JSON: %v\n", err)
		return a.rt.NewUndefined()
	}
	k, ok := args[2].Float64()
	if !ok || k <= 0 {
		fmt.Fprintln(os.Stderr, "forge: forge_vector_search: k must be a positive number")
		return a.rt.NewUndefined()
	}
	results, err := store.Search(query, int(k))
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: %v\n", err)
		return a.rt.NewUndefined()
	}
	data, err := json.Marshal(results)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: vector: marshal results: %v\n", err)
		return a.rt.NewUndefined()
	}
	return a.rt.NewString(string(data))
}

// vectorStoreFor resolves the integer handle in args[0] to a live store.
func (a *Agent) vectorStoreFor(args []quickjs.Value) *vector.Store {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "forge: vector call requires a store handle")
		return nil
	}
	f, ok := args[0].Float64()
	if !ok {
		fmt.Fprintln(os.Stderr, "forge: vector store handle must be a number")
		return nil
	}
	handle := int(f)
	a.vecMu.Lock()
	store := a.vecStores[handle]
	a.vecMu.Unlock()
	if store == nil {
		fmt.Fprintf(os.Stderr, "forge: unknown vector store handle %d\n", handle)
	}
	return store
}

// closeVectorStores closes every open store and forgets the handles. The
// caller must not hold a.vecMu.
func (a *Agent) closeVectorStores() {
	a.vecMu.Lock()
	stores := a.vecStores
	a.vecStores = make(map[int]*vector.Store)
	a.vecHandles = make(map[string]int)
	a.vecNext = 0
	a.vecMu.Unlock()

	for _, store := range stores {
		_ = store.Close()
	}
}

// consoleLog implements console_log: arguments are rendered and printed
// separated by a single space, followed by a newline.
func (a *Agent) consoleLog(args []quickjs.Value) quickjs.Value {
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		switch {
		case arg.IsString():
			parts = append(parts, arg.String())
		case arg.IsNumber():
			if d, ok := arg.Float64(); ok {
				parts = append(parts, fmt.Sprintf("%g", d))
			} else {
				parts = append(parts, "NaN")
			}
		case arg.IsUndefined():
			parts = append(parts, "undefined")
		default:
			// Objects, arrays, booleans, null: reuse the engine's ToString.
			parts = append(parts, arg.ToString())
		}
	}
	line := strings.Join(parts, " ")
	if a.out != nil {
		// Buffered: one Println per line would be one syscall per line.
		_, _ = fmt.Fprintln(a.out, line)
	} else {
		fmt.Println(line)
	}
	// The zero Value means "undefined": the dispatch layer leaves the result
	// as JS_UNDEFINED, so no runtime lock is needed just to make a JS value.
	return quickjs.Value{}
}

// flushOutput pushes any buffered console_log lines to stdout.
func (a *Agent) flushOutput() {
	if a.out != nil {
		_ = a.out.Flush()
	}
}

// sameFilePath compares two paths, honouring Windows case-insensitivity.
func sameFilePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
