// Package main: forge init — scaffold a new agent project.
//
// Usage:
//
//	forge init <project-name> [--template=<template>] [--force]
//
// Templates:
//
//	agent       (default) — minimal agent that calls a fake LLM and prints result
//	mcp-server  — agent that also exposes an MCP server with one tool
//	rag         — agent with built-in vector store + document ingestion
//	mcp-client  — agent that connects to a real MCP server and calls its tools
//
// After scaffolding, prints next-steps instructions and exits.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// templates maps template name → map[filename]content
var templates = map[string]map[string]string{
	"agent": {
		"agent.ts":   tmplAgentTS,
		"forge.json": tmplManifest,
		"README.md":  tmplReadme,
		".gitignore": tmplGitignore,
	},
	"mcp-server": {
		"agent.ts":   tmplMCPServerTS,
		"forge.json": tmplManifestMCP,
		"README.md":  tmplReadmeMCP,
		".gitignore": tmplGitignore,
	},
	"rag": {
		"agent.ts":         tmplRagTS,
		"forge.json":       tmplManifestRAG,
		"README.md":        tmplReadmeRAG,
		"docs/example.txt": tmplRagDoc,
		".gitignore":       tmplGitignore,
	},
	"mcp-client": {
		"agent.ts":   tmplMCPClientTS,
		"forge.json": tmplManifestMCPClient,
		"README.md":  tmplReadmeMCPClient,
		".gitignore": tmplGitignore,
	},
}

const availableTemplates = "agent | mcp-server | rag | mcp-client"

// reservedNames are Windows device names that cannot be used as directory
// names on Windows (and are a portability trap everywhere else).
var reservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

func cmdInit(args []string) error {
	// Manual flag parser: accept --template=X (or --template X) anywhere.
	// Go's flag.Parse stops at the first positional arg, which is bad UX.
	tmpl := "agent"
	force := false
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--template" || a == "-t":
			if i+1 >= len(args) {
				return fmt.Errorf("forge init: %s requires a value", a)
			}
			tmpl = args[i+1]
			i++ // skip the value
		case strings.HasPrefix(a, "--template="):
			tmpl = strings.TrimPrefix(a, "--template=")
		case strings.HasPrefix(a, "-t="):
			tmpl = strings.TrimPrefix(a, "-t=")
		case a == "--force" || a == "-f":
			force = true
		case a == "-h" || a == "--help":
			return errHelp
		case strings.HasPrefix(a, "-"):
			// Without this, `forge init --force` used to be treated as a
			// project named "--force".
			return fmt.Errorf("forge init: unknown flag %q", a)
		default:
			positional = append(positional, a)
		}
	}

	switch len(positional) {
	case 0:
		return fmt.Errorf("forge init: missing project name (e.g. forge init my-agent)")
	case 1:
		// ok
	default:
		return fmt.Errorf("forge init: expected one project name, got %d: %v",
			len(positional), positional)
	}
	name := positional[0]

	// Accept paths (`scratch/my-agent`, absolute dirs) as well as bare
	// names: only the final component has to be a valid project name.
	dir, projectName, err := projectPath(name)
	if err != nil {
		return err
	}
	if _, ok := templates[tmpl]; !ok {
		return fmt.Errorf("forge init: unknown template %q (available: %s)", tmpl, availableTemplates)
	}

	createdRoot := false
	info, statErr := os.Stat(dir)
	switch {
	case statErr == nil && !info.IsDir():
		return fmt.Errorf("forge init: %q already exists and is not a directory", dir)
	case statErr == nil:
		if !force {
			return fmt.Errorf("forge init: directory %q already exists (use --force to write template files into it)", dir)
		}
		fmt.Printf("warning: %q already exists; overwriting template files (--force)\n", dir)
	case os.IsNotExist(statErr):
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("forge init: mkdir %s: %w", dir, err)
		}
		createdRoot = true
	default:
		return fmt.Errorf("forge init: cannot stat %q: %w", dir, statErr)
	}

	// On failure, do not leave a half-written project behind (only when we
	// created the directory ourselves; never delete a user's existing dir).
	cleanup := func() {
		if createdRoot {
			_ = os.RemoveAll(dir)
		}
	}

	// Write in deterministic order: map iteration order is randomized, which
	// made the output and partial-failure behavior non-reproducible.
	files := templates[tmpl]
	relpaths := make([]string, 0, len(files))
	for relpath := range files {
		relpaths = append(relpaths, relpath)
	}
	sort.Strings(relpaths)

	for _, relpath := range relpaths {
		fullpath := filepath.Join(dir, relpath)
		// Defence in depth: template keys are compile-time constants, but a
		// write must never escape the project directory.
		if !pathWithin(dir, fullpath) {
			cleanup()
			return fmt.Errorf("forge init: refusing to write outside %q: %s", dir, relpath)
		}
		if err := os.MkdirAll(filepath.Dir(fullpath), 0o755); err != nil {
			cleanup()
			return fmt.Errorf("forge init: mkdir for %s: %w", relpath, err)
		}
		// Replace ${NAME} placeholder with the project name in content.
		rendered := strings.ReplaceAll(files[relpath], "${NAME}", projectName)
		if err := os.WriteFile(fullpath, []byte(rendered), 0o644); err != nil {
			cleanup()
			return fmt.Errorf("forge init: write %s: %w", relpath, err)
		}
		fmt.Printf("  + %s\n", relpath)
	}
	// Print next steps
	fmt.Println()
	fmt.Printf("OK Project %q created with template %q.\n", projectName, tmpl)
	fmt.Println()
	fmt.Println("Next steps:")
	fmt.Printf("  cd %s\n", dir)
	fmt.Printf("  forge run agent.ts          # run agent once\n")
	fmt.Printf("  forge dev agent.ts          # run with hot-reload\n")
	fmt.Println()
	fmt.Println("Edit agent.ts to start building.")
	return nil
}

// projectPath splits the `forge init` argument into the directory to create
// and the project name used in generated files. Paths — including absolute
// ones and Windows-style backslash separators — are supported so
// `forge init scratch/my-agent` works on every platform; only the final
// component has to be a valid project name.
func projectPath(raw string) (dir, name string, err error) {
	// Accept both '/' and '\' as separators on every platform: a path typed
	// on Windows (`scratch\my-agent`) must behave the same on Unix, so only
	// the final component is used as the project name.
	normalized := strings.ReplaceAll(raw, "\\", string(filepath.Separator))
	name = filepath.Base(filepath.Clean(normalized))
	if raw == "" || name == "." || name == ".." || !isValidProjectName(name) {
		return "", "", fmt.Errorf("forge init: invalid project name %q "+
			"(use 2-64 chars: lowercase letters, digits, '-', '_'; must start with a letter or digit)", raw)
	}

	// init writes files: never let a path component climb out of the
	// directory the user named. isAbs is preserved for the real dir.
	for _, part := range strings.FieldsFunc(normalized, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if part == ".." {
			return "", "", fmt.Errorf("forge init: project path %q must not contain '..'", raw)
		}
	}
	return filepath.Clean(normalized), name, nil
}

// isValidProjectName restricts names to a portable, shell-friendly set.
// It also rejects Windows reserved device names, which would create a
// directory that some tools cannot open.
func isValidProjectName(s string) bool {
	if len(s) < 2 || len(s) > 64 {
		return false
	}
	if reservedNames[strings.ToLower(s)] {
		return false
	}
	for i, c := range s {
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLower && !isDigit {
			return false
		}
		if !isLower && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// pathWithin reports whether target is inside root (or equal to it).
func pathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ──── Templates ────
// NOTE: Go raw strings (backtick-delimited) cannot contain backticks.
// Templates below use 4-space indentation instead of triple-backtick
// fenced code blocks in markdown to avoid that limitation.

const tmplManifest = `{
  "name": "${NAME}",
  "version": "0.0.0",
  "description": "Forge agent — generated by forge init",
  "runtime": ">=0.0.1",
  "main": "agent.ts",
  "template": "agent"
}
`

const tmplManifestMCP = `{
  "name": "${NAME}",
  "version": "0.0.0",
  "description": "Forge MCP server agent — generated by forge init --template=mcp-server",
  "runtime": ">=0.0.1",
  "main": "agent.ts",
  "template": "mcp-server"
}
`

const tmplManifestRAG = `{
  "name": "${NAME}",
  "version": "0.0.0",
  "description": "Forge RAG agent — generated by forge init --template=rag",
  "runtime": ">=0.0.1",
  "main": "agent.ts",
  "template": "rag",
  "vectorStore": {
    "path": ".forge/vector.sqlite",
    "dimension": 1536
  }
}
`

const tmplManifestMCPClient = `{
  "name": "${NAME}",
  "version": "0.0.0",
  "description": "Forge MCP client agent — generated by forge init --template=mcp-client",
  "runtime": ">=0.0.1",
  "main": "agent.ts",
  "template": "mcp-client"
}
`

const tmplMCPClientTS = `// ${NAME} — agent that connects to MCP servers
//
// Generated by: forge init ${NAME} --template=mcp-client
//
// The runtime spawns the MCP server as a subprocess and speaks JSON-RPC 2.0
// over stdio. Requires Node.js (npx) so the server can be fetched on demand:
//
//     npx -y @modelcontextprotocol/server-filesystem <root>
//
// The root directory the server is allowed to touch. It defaults to the
// current directory, which works on every platform; use an absolute path
// (e.g. "/tmp" or "C:/Temp") to expose something else.

const root = ".";

// 1. Connect — returns an integer handle, or undefined if the server could
//    not be started (the reason is printed on stderr).
const handle = forge_mcp_connect(
  "npx", "-y", "@modelcontextprotocol/server-filesystem", root
);

// 2. List tools — the runtime returns the server's tool list as JSON.
const tools = JSON.parse(forge_mcp_list_tools(handle));

// 3. Call a tool — arguments are a JSON string, the result is text.
const listing = forge_mcp_call_tool(
  handle, "list_directory", JSON.stringify({ path: root })
);

// Avoid a ternary here: the prototype's type stripper is line-oriented and
// object literals containing ':' are the fragile case it handles least well.
let firstTool = "none";
if (tools.length > 0) {
  firstTool = tools[0].name;
}

console_log("tools: " + tools.length);
console_log(listing);

// Last expression = the agent's structured result.
JSON.stringify({
  toolCount: tools.length,
  firstTool: firstTool,
  result: listing
});
`

const tmplAgentTS = `// ${NAME} — agent entry point
//
// Generated by: forge init ${NAME} --template=agent
//
// Edit this file to define your agent. The runtime executes top-level
// expressions on every run. The value of the last expression is printed
// as the agent's result.

interface AgentInput {
  prompt: string;
  temperature: number;
}

interface AgentOutput {
  response: string;
  toolCalls: number;
}

// Agent entrypoint — receives input, returns output.
function runAgent(input: AgentInput): AgentOutput {
  // TODO: replace this stub with a real LLM call via forge.llm.invoke(...)
  const response = "Hello from agent ${NAME} (got: " + input.prompt + ")";
  return {
    response,
    toolCalls: 0,
  };
}

// Top-level execution — when forge runs this file, this is the entrypoint.
const input: AgentInput = {
  prompt: "test prompt",
  temperature: 0.7,
};
const output: AgentOutput = runAgent(input);
// console_log is a Go-backed function exposed by the runtime (the prototype
// has no console object yet): JS calls into Go, which prints the arguments.
console_log(JSON.stringify(output));
// Last expression is returned to the runtime and printed.
JSON.stringify(output);
`

const tmplMCPServerTS = `// ${NAME} — agent + MCP server
//
// Generated by: forge init ${NAME} --template=mcp-server
//
// This agent exposes itself as an MCP server with one tool: "greet".
// Other agents (Claude Desktop, Zed, another Forge agent) can
// consume it. In production (v0.1+), forge.mcp.serve({...}) registers
// the tools; in the prototype skeleton, we just exercise greet() locally.

interface GreetArgs {
  name: string;
}

// Tool: greet — returns a greeting for the given name.
// Production exposes this via the MCP server.
function greet(args: GreetArgs): string {
  return "Hello, " + args.name + "! — from ${NAME}";
}

// Agent entrypoint: demonstrate the tool locally for now.
// The last expression is returned to the runtime and printed.
JSON.stringify(greet({ name: "world" }));
`

const tmplRagTS = `// ${NAME} — RAG agent with the built-in vector store
//
// Generated by: forge init ${NAME} --template=rag
//
// The vector store is SQLite + sqlite-vec: embeddings and metadata live in a
// single file (.forge/vector.sqlite), so retrieval is one ACID query instead
// of a network round-trip to a separate vector service — nothing can drift
// between the index and the metadata it points at.
//
// Builtins, registered by the runtime:
//   forge_vector_open(path, dim)                   -> integer handle | undefined
//   forge_vector_add(handle, vectorJson, metaJson) -> row id | undefined
//   forge_vector_search(handle, vectorJson, k)     -> JSON string | undefined
//
// forge.llm.embed() does not exist yet, so this template ships a small lexical
// embedding (hashing bag of words). Swap embed() for a real model when the LLM
// router lands; the store, search and answer code stay the same.

declare function forge_vector_open(path: string, dim: number): number | undefined;
declare function forge_vector_add(handle: number, vectorJson: string, metadataJson: string): number | undefined;
declare function forge_vector_search(handle: number, vectorJson: string, k: number): string | undefined;

interface Doc {
  id: number;
  text: string;
}

interface SearchHit {
  id: number;
  distance: number;
  metadata: { text?: string };
}

interface RagResult {
  answer: string;
  sources: string[];
}

const DIM = 1536;
// Relative paths resolve against this file's directory, so the store lands in
// .forge/ next to agent.ts no matter where forge run is invoked from.
const STORE_PATH = ".forge/vector.sqlite";

const DOCS: Doc[] = [
  { id: 1, text: "Forge is a single-binary AI agent runtime written in Go with an embedded QuickJS engine." },
  { id: 2, text: "The built-in vector store keeps embeddings and metadata in one SQLite file and searches them with sqlite-vec." },
  { id: 3, text: "Agents are plain TypeScript files, and forge dev reloads them on save in about 50 milliseconds." },
  { id: 4, text: "forge init scaffolds an agent, an MCP server or a RAG project from an embedded template." },
];

// hash32 is an FNV-1a variant returning a non-negative int32.
function hash32(text: string, seed: number): number {
  let h = seed | 0;
  for (let i = 0; i < text.length; i++) {
    h = (h ^ text.charCodeAt(i)) * 16777619;
  }
  return h >>> 0;
}

// embed turns text into a unit-length vector by hashing each word into one
// dimension. It is not semantic like a real model, but it is deterministic:
// the same word always lands in the same dimension, so shared words raise
// cosine similarity and the ranking below is meaningful.
function embed(text: string): number[] {
  const vec: number[] = new Array(DIM);
  for (let i = 0; i < DIM; i++) {
    vec[i] = 0;
  }
  const words = text.toLowerCase().split(/[^a-z0-9]+/);
  for (let w = 0; w < words.length; w++) {
    const word = words[w];
    if (word.length === 0) {
      continue;
    }
    const idx = hash32(word, 0x811c9dc5) % DIM;
    const sign = hash32(word, 0x9e3779b9) % 2 === 0 ? 1 : -1;
    vec[idx] += sign;
  }
  let norm = 0;
  for (let i = 0; i < DIM; i++) {
    norm += vec[i] * vec[i];
  }
  norm = Math.sqrt(norm);
  if (norm === 0) {
    return vec;
  }
  for (let i = 0; i < DIM; i++) {
    vec[i] = vec[i] / norm;
  }
  return vec;
}

const handle = forge_vector_open(STORE_PATH, DIM);
if (handle === undefined) {
  throw new Error("could not open the vector store at " + STORE_PATH);
}

// search embeds the query, asks the store for the k nearest rows and decodes
// the JSON reply. The store returns hits ordered by cosine distance.
function search(question: string, k: number): SearchHit[] {
  const raw = forge_vector_search(handle, JSON.stringify(embed(question)), k);
  if (raw === undefined) {
    return [];
  }
  return JSON.parse(raw) as SearchHit[];
}

// Seed once. An exact match on the first document means an earlier run already
// indexed everything — the store persists, so re-indexing would duplicate rows.
const existing = search(DOCS[0].text, 1);
const alreadyIndexed = existing.length > 0 && existing[0].distance < 0.001;

let added = 0;
if (!alreadyIndexed) {
  for (let d = 0; d < DOCS.length; d++) {
    const doc = DOCS[d];
    forge_vector_add(handle, JSON.stringify(embed(doc.text)), JSON.stringify({ id: doc.id, text: doc.text }));
    added++;
  }
}

function answerQuestion(question: string): RagResult {
  // 1. Retrieve the top-3 most relevant documents from the vector store.
  const hits = search(question, 3);
  const sources: string[] = [];
  for (let i = 0; i < hits.length; i++) {
    sources.push(hits[i].metadata.text || "");
  }
  const context = sources.join("\n");

  // 2. Build the prompt with the retrieved context, exactly as it would be
  // sent to forge.llm.invoke() once the LLM router lands (Q2).
  const prompt = "Context:\n" + context + "\n\nQuestion: " + question;

  // 3. No LLM yet, so the best retrieved passage stands in for the generated
  // answer. Everything above this line is the retrieval half of RAG.
  const answer = "Top match for '" + question + "': " + (sources[0] || "(store is empty)") +
    " [" + prompt.length + " chars of context]";

  return { answer, sources };
}

// Top-level: ask a test question. The last expression is printed by the runtime.
const question = "How does the vector store keep embeddings and metadata together?";
JSON.stringify({ added: added, alreadyIndexed: alreadyIndexed, result: answerQuestion(question) });
`

const tmplRagDoc = `This is a sample document for the ${NAME} RAG agent.

It stands in for the kind of content a real knowledge base holds:
markdown, plain text or PDF notes that get indexed once and retrieved
by similarity at query time.

The template keeps its corpus in the DOCS array in agent.ts, because
Forge has no file-system builtin yet. Once one lands (or when you wire
an embedding model), read docs/ at startup, embed each file and call
forge_vector_add() for every chunk — the query path does not change.

The store lives at .forge/vector.sqlite: embeddings and metadata in
one SQLite file, searched with sqlite-vec. Delete it to re-index.
`

const tmplReadme = "# ${NAME}\n\n" +
	"A Forge agent — generated with forge init --template=agent.\n\n" +
	"## Quick start\n\n" +
	"    forge dev agent.ts    # run with hot-reload\n\n" +
	"## Project structure\n\n" +
	"- agent.ts     — agent entry point\n" +
	"- forge.json   — project manifest\n" +
	"- .gitignore   — ignores .forge/ runtime directory\n\n" +
	"## Editing\n\n" +
	"Open agent.ts and modify runAgent() to define your agent's behavior.\n" +
	"Use forge dev for hot-reload during development.\n\n" +
	"## Deployment (v0.1+)\n\n" +
	"    forge deploy --target=linux/amd64\n\n" +
	"Produces a single ~30MB binary containing your agent + the runtime.\n"

const tmplReadmeMCP = "# ${NAME}\n\n" +
	"A Forge agent that also serves as an MCP server — generated with\n" +
	"forge init --template=mcp-server.\n\n" +
	"## Quick start\n\n" +
	"    forge dev agent.ts         # dev with hot-reload\n" +
	"    # In another terminal:\n" +
	"    forge serve agent.ts       # expose as MCP server (production: v0.1+)\n\n" +
	"## Consumed by\n\n" +
	"Once forge serve runs (v0.1+), this agent exposes the greet tool\n" +
	"that any MCP-compatible client can call:\n" +
	"- Claude Desktop\n" +
	"- Zed\n" +
	"- Cursor\n" +
	"- Another Forge agent\n\n" +
	"## Adding tools\n\n" +
	"Edit agent.ts and add more function toolName(args) exports —\n" +
	"Forge auto-registers them as MCP tools.\n"

const tmplReadmeRAG = "# ${NAME}\n\n" +
	"A Forge RAG agent with the built-in vector store — generated with\n" +
	"forge init --template=rag.\n\n" +
	"## Quick start\n\n" +
	"    forge run agent.ts                # index (first run) then retrieve\n" +
	"    forge dev agent.ts                # same, with hot-reload\n\n" +
	"## How it works\n\n" +
	"1. forge_vector_open(path, dim) opens (or creates) the store and returns an\n" +
	"   integer handle. Vectors and metadata live in one SQLite file, so the\n" +
	"   index cannot drift from the documents it points at.\n" +
	"2. forge_vector_add(handle, vectorJson, metadataJson) inserts one vector in\n" +
	"   a transaction. Vectors are JSON arrays of numbers (JSON has no float32).\n" +
	"3. forge_vector_search(handle, vectorJson, k) returns the k nearest rows as\n" +
	"   JSON: [{ id, distance, metadata }, ...], closest first.\n" +
	"4. The template feeds the retrieved passages into a prompt — swap the\n" +
	"   stand-in answer for forge.llm.invoke() when the LLM router lands.\n\n" +
	"## Embeddings\n\n" +
	"forge.llm.embed() does not exist yet, so agent.ts uses a deterministic\n" +
	"lexical embedding (hashing bag of words, 1536 dims). Replace embed() with\n" +
	"a real model: the store, the search call and the answer code are unchanged.\n\n" +
	"## Adding documents\n\n" +
	"Append to the DOCS array in agent.ts (or read files at startup once a\n" +
	"file-system builtin lands). The store seeds itself only once; delete\n" +
	".forge/vector.sqlite to re-index from scratch.\n\n" +
	"## Customization\n\n" +
	"Edit answerQuestion() to change the retrieval width (k), the prompt\n" +
	"template and the model parameters.\n"

const tmplReadmeMCPClient = "# ${NAME}\n\n" +
	"A Forge agent that connects to MCP servers — generated with\n" +
	"forge init --template=mcp-client.\n\n" +
	"## Quick start\n\n" +
	"Prerequisites: Node.js (for npx) and network access the first time,\n" +
	"so npx can download the filesystem server.\n\n" +
	"    forge run agent.ts\n\n" +
	"## How it works\n\n" +
	"1. forge_mcp_connect(command, args...) spawns the server and returns an\n" +
	"   integer handle.\n" +
	"2. forge_mcp_list_tools(handle) returns JSON describing the tools.\n" +
	"3. forge_mcp_call_tool(handle, name, argsJson) returns the tool's text.\n\n" +
	"On failure the builtins print the reason to stderr and return undefined,\n" +
	"so guard with if (handle === undefined) { ... }.\n\n" +
	"## Using another server\n\n" +
	"Replace the command in agent.ts. Examples:\n\n" +
	"    forge_mcp_connect(\"npx\", \"-y\", \"@modelcontextprotocol/server-github\");\n" +
	"    forge_mcp_connect(\"uvx\", \"mcp-server-sqlite\", \"--db-path\", \"./test.db\");\n\n" +
	"The server's environment is inherited from the forge process, so\n" +
	"API tokens (e.g. GITHUB_PERSONAL_ACCESS_TOKEN) can be set beforehand.\n"

const tmplGitignore = "# Forge runtime artifacts\n" +
	".forge/\n" +
	"*.sqlite\n" +
	"*.sqlite-wal\n\n" +
	"# OS noise\n" +
	".DS_Store\n" +
	"Thumbs.db\n\n" +
	"# Editor noise\n" +
	".vscode/\n" +
	".idea/\n" +
	"*.swp\n"
