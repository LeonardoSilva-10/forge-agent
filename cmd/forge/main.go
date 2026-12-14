// Package main is the entrypoint for the `forge` CLI.
//
//	forge init <name> [--template=agent|mcp-server|rag|mcp-client]
//	forge run  <file> [--timeout=5s] [--max-memory=64MB]
//	forge dev  <file> [--timeout=5s] [--max-memory=64MB]
//	forge version
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/leonardosilva-10/forge-agent/pkg/quickjs"
	"github.com/leonardosilva-10/forge-agent/pkg/runtime"
)

const version = "0.0.2-prototype"

// errHelp is returned by the argument parsers when the user asked for help.
var errHelp = errors.New("help requested")

func usage() {
	fmt.Fprintln(os.Stderr, `forge — runtime for AI agents (prototype)

Usage:
  forge init <name> [--template=agent|mcp-server|rag|mcp-client] [--force]
                         Scaffold a new agent project
  forge run <file>       Run an agent .ts or .js file once
  forge dev <file>       Run with hot-reload on each save
  forge version          Print the version

Options for run/dev:
  --timeout=5s           Abort the run after the limit (0 disables)
  --max-memory=64MB      QuickJS heap limit (64M, 512KB, or bytes)

Examples:
  forge init my-agent                              # default template
  forge init my-server --template=mcp-server       # MCP server
  forge init my-rag --template=rag                 # RAG with vector store
  forge init my-client --template=mcp-client       # MCP client
  forge run examples/hello.ts --timeout=2s
  forge dev agent.ts

Agent code runs inside QuickJS with no host capabilities exposed: no
filesystem, network or process access. TypeScript is transpiled with
esbuild. QuickJS is linked via cgo, so 'run'/'dev' require a binary built
with CGO_ENABLED=1; 'init' and 'version' work on any build.`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "version", "-v", "--version":
		fmt.Printf("forge %s\n", version)
		fmt.Printf("quickjs linked via cgo: %v\n", quickjsAvailable())
	case "init":
		err = cmdInit(args)
	case "run":
		err = cmdRun(args)
	case "dev":
		err = cmdDev(args)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "error: unknown command %q\n\n", cmd)
		usage()
		os.Exit(1)
	}
	if errors.Is(err, errHelp) {
		usage()
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// cmdRun loads and executes an agent file one time.
func cmdRun(args []string) error {
	opts, err := parseRunArgs("run", args)
	if err != nil {
		return err
	}
	agent, err := runtime.Load(opts.file)
	if err != nil {
		return err
	}
	defer agent.Close()
	applyOptions(agent, opts)

	val, err := agent.Run()
	if err != nil {
		return err
	}
	defer val.Free()
	printResult(os.Stdout, agent, val, "")
	return nil
}

// cmdDev runs the agent once, then re-runs it on every save until Ctrl+C.
func cmdDev(args []string) error {
	opts, err := parseRunArgs("dev", args)
	if err != nil {
		return err
	}
	agent, err := runtime.Load(opts.file)
	if err != nil {
		return err
	}
	defer agent.Close()
	applyOptions(agent, opts)

	if val, runErr := agent.Run(); runErr != nil {
		fmt.Fprintf(os.Stderr, "[initial] error: %v\n", runErr)
	} else {
		printResult(os.Stdout, agent, val, "[initial] ")
		val.Free()
	}

	fmt.Printf("[forge dev] watching %s (timeout %s, Ctrl+C to stop)\n", agent.Path(), opts.timeout)

	if err := agent.WatchHotReload(func(result quickjs.Value, reloadErr error) {
		if reloadErr != nil {
			fmt.Printf("[reload] error: %v\n", reloadErr)
			return
		}
		// The runtime frees result as soon as this callback returns.
		printResult(os.Stdout, agent, result, "[reload] ")
	}); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	<-ctx.Done()
	fmt.Println()
	fmt.Println("[forge dev] shutting down")
	return nil
}

// applyOptions pushes the CLI limits into the agent.
func applyOptions(agent *runtime.Agent, opts runOptions) {
	agent.SetTimeout(opts.timeout)
	if opts.maxMemory > 0 {
		agent.SetMemoryLimit(opts.maxMemory)
	}
}

// printResult renders a JS result in a developer-friendly format.
func printResult(w io.Writer, agent *runtime.Agent, val quickjs.Value, prefix string) {
	switch {
	case val.IsUndefined():
		fmt.Fprintf(w, "%s[result] undefined\n", prefix)
	case val.IsString():
		fmt.Fprintf(w, "%s[result:string] %s\n", prefix, val.String())
	case val.IsNumber():
		if d, ok := val.Float64(); ok {
			fmt.Fprintf(w, "%s[result:number] %v\n", prefix, d)
			return
		}
		fmt.Fprintf(w, "%s[result:other] (non-finite number)\n", prefix)
	default:
		if s, err := agent.JSONStringify(val); err == nil && s != "" {
			fmt.Fprintf(w, "%s[result:json] %s\n", prefix, s)
			return
		}
		fmt.Fprintf(w, "%s[result:other] (not JSON-serializable)\n", prefix)
	}
}

// runOptions holds the parsed flags for run/dev.
type runOptions struct {
	file      string
	timeout   time.Duration
	maxMemory int64
}

// parseRunArgs parses flags and exactly one positional file argument.
// Flags may appear before or after the file name.
func parseRunArgs(command string, args []string) (runOptions, error) {
	opts := runOptions{timeout: 5 * time.Second}
	var positional []string

	needValue := func(i int, name string) (string, error) {
		if i+1 >= len(args) {
			return "", fmt.Errorf("%s requires a value", name)
		}
		return args[i+1], nil
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			return opts, errHelp
		case arg == "--timeout" || arg == "-timeout":
			raw, err := needValue(i, arg)
			if err != nil {
				return opts, err
			}
			d, err := time.ParseDuration(raw)
			if err != nil || d < 0 {
				return opts, fmt.Errorf("invalid --timeout %q (use e.g. 500ms, 5s)", raw)
			}
			opts.timeout = d
			i++
		case strings.HasPrefix(arg, "--timeout="):
			raw := strings.TrimPrefix(arg, "--timeout=")
			d, err := time.ParseDuration(raw)
			if err != nil || d < 0 {
				return opts, fmt.Errorf("invalid --timeout %q (use e.g. 500ms, 5s)", raw)
			}
			opts.timeout = d
		case arg == "--max-memory" || arg == "-max-memory":
			raw, err := needValue(i, arg)
			if err != nil {
				return opts, err
			}
			n, err := parseByteSize(raw)
			if err != nil {
				return opts, err
			}
			opts.maxMemory = n
			i++
		case strings.HasPrefix(arg, "--max-memory="):
			raw := strings.TrimPrefix(arg, "--max-memory=")
			n, err := parseByteSize(raw)
			if err != nil {
				return opts, err
			}
			opts.maxMemory = n
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("unknown flag %q", arg)
		default:
			positional = append(positional, arg)
		}
	}

	switch len(positional) {
	case 0:
		return opts, fmt.Errorf("forge %s requires a file argument", command)
	case 1:
		opts.file = positional[0]
	default:
		return opts, fmt.Errorf("forge %s accepts exactly one file, got %d: %v", command, len(positional), positional)
	}
	return opts, nil
}

// parseByteSize parses sizes such as "67108864", "64MB", "64M", "512KB".
func parseByteSize(raw string) (int64, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	mult := int64(1)
	suffixes := []struct {
		name string
		mult int64
	}{
		{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10},
		{"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10},
		{"B", 1},
	}
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf.name) {
			mult = suf.mult
			s = strings.TrimSpace(strings.TrimSuffix(s, suf.name))
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid --max-memory %q (use e.g. 64MB or a byte count)", raw)
	}
	if n > (1<<62)/mult {
		return 0, fmt.Errorf("--max-memory %q is too large", raw)
	}
	return n * mult, nil
}

// quickjsAvailable reports whether this binary was linked with cgo + QuickJS.
func quickjsAvailable() bool {
	rt, err := quickjs.NewRuntime()
	if err != nil {
		return false
	}
	rt.Close()
	return true
}
