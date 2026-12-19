# CodeTour

> **A better way to review AI-generated code changes.**
> Turn large diffs into an interactive, traceable code review tour.

When Claude Code, Codex, or Cursor finishes a batch edit across a dozen files, reading a flat alphabetical Git diff makes it hard to follow the story. **CodeTour** reorganizes those exact changes into a logical reading tour—with deterministic AST-mapped chunks, grounded risk cards, syntax-highlighted diffs, one-click VS Code/Cursor jumps, and multi-select rework prompts—all inside a single offline HTML file.

```text
┌─────────────────────────────────────────────────────────┐
│ CodeTour   worktree · main    Files: 12   Chunks: 28    │
├──────────────────────┬──────────────────────────────────┤
│  Overview            │  c_0004  src/auth/session.ts     │
│                      │  symbol: createSession · exact   │
│  Review Story        │  [Select] [Copy] [Open VS Code]  │
│  01. Data types      ├──────────────────────────────────┤
│  02. Core logic      │  @@ -10,4 +10,7 @@               │
│  03. UI updates      │  -  return token(user.id);       │
│                      │  +  return token(user.id, roles);│
│  Potential Risks     │                                  │
│  [medium] Token...   │                                  │
│                      │                                  │
│  [Rework Prompt]     │                                  │
└──────────────────────┴──────────────────────────────────┘
```

## Quick Start

### 1. Build the CLI

```bash
make build
# Optional: put it on your PATH
cp ./codetour /usr/local/bin/codetour
```

### 2. Install the Skill

Copy or symlink `skills/review-tour` into your coding agent's skills directory (for example `~/.agents/skills/review-tour` or `~/.claude/skills/review-tour`).

No separate LLM API key or provider configuration is needed—the skill uses whichever model your agent already has.

### 3. Run `/review-tour`

After your AI agent finishes editing code, invoke:

```text
/review-tour
```

It extracts changes, builds an AST-backed chunk manifest, organizes the tour, validates every chunk ID against the manifest, and opens `.codetour/current/report.html` in your browser.

---

## Standalone CLI Usage

`codetour` works independently of any agent skill:

```bash
# 1. Extract diff + AST chunks + snapshot + line-number-free llm-input.json
codetour prepare --scope worktree
codetour prepare --scope staged
codetour prepare --base origin/main

# 2. Strictly validate tour.json against JSON Schema and manifest constraints
codetour validate \
  --manifest .codetour/current/manifest.json \
  --tour .codetour/current/tour.json

# 3. Render self-contained report.html (and open in browser)
codetour render --input .codetour/current --open
```

Generated artifacts live in `.codetour/current/`:

- `snapshot.json` — Git ref, HEAD commit, and SHA-256 file fingerprints for stale detection.
- `manifest.json` — Authoritative chunks, diff hunks, and exact/fallback/unavailable source locations.
- `llm-input.json` — Line-number-free semantic input: single-file with inline chunks for small diffs, or lightweight global index (metadata + `chunk_index` + batch references, no duplicate source excerpts) for large diffs.
- `batches/batch_NNN.json` — Per-batch chunk payloads generated when a diff exceeds single-batch chunk or character limits.
- `batch-summaries/batch_NNN.summary.json` — Stage 1 lightweight batch analysis summaries (with inferred-only cross-batch links) consumed by Stage 2 global orchestration and verified by `codetour validate` / `codetour render`.
- `tour.json` — Agent-generated narrative grouping chunks and grounded review risks.
- `report.html` — Single self-contained HTML file (no CDN, no Node.js, no local server required).

## Why CodeTour Is Safe & Reliable

- **Zero LLM line numbers**: All source locations and `vscode://` / `cursor://` links come strictly from deterministic Go/Tree-sitter AST parsing and manifest mapping.
- **100% chunk coverage**: `codetour validate` rejects unknown `chunk_id`s, missing chunks, duplicate assignments, risks without evidence, incomplete JSON, and disallowed fields.
- **No silent drops**: Unsupported languages, binary files, oversized files, and AST parse failures degrade gracefully to hunk/file chunks.
- **Stale snapshot detection**: `codetour render` refuses to claim old line numbers are valid after files change (pass `--allow-stale` to view with stale locations disabled).
- **Offline & private**: Embedded frontend via Go `embed`; no telemetry, no CDN requests, no scripts executed from the reviewed repository.

## Platform & Build Requirements

- **Runtime**: Single native binary—no Node.js, no Python, no web server. Works on macOS, Linux, and Windows (`open` / `xdg-open` / `rundll32`).
- **Build time**: Go 1.24+ with **CGO enabled** and a C11 compiler (`clang` / `gcc`) is required because TypeScript and TSX AST parsing uses official `tree-sitter` C grammars (`github.com/tree-sitter/tree-sitter-typescript`). Go AST parsing uses the standard library `go/parser`.
- **Frontend rebuilds**: Node.js is only needed when modifying `web/`. The built single-file template is committed at `internal/report/dist/index.html` so `go build` works standalone.

## Development & Tests

```bash
# Install frontend deps (only needed if editing web/)
make web-install

# Run frontend tests & rebuild embedded report template
make web-test web-build

# Run Go vet, tests, and build binary
make vet test build

# Everything at once
make check
```

## Project Layout

```text
cmd/codetour/          CLI entrypoint
internal/git/          Git scope collection, safe path join, fingerprints
internal/diff/         Unified diff parser (renames, binary, spaces)
internal/parser/       Go stdlib & Tree-sitter TypeScript/TSX parsers
internal/chunk/        AST-to-chunk mapping, multi-hunk merge, fallback
internal/manifest/     Types, snapshot freshness check, LLM input/batching
internal/schema/       Embedded JSON Schema Draft 2020-12 validator
internal/tour/         Strict anti-hallucination validator
internal/editor/       VS Code / Cursor deep links & browser launcher
internal/report/       Go embed single-file HTML injector (XSS-safe)
internal/cli/          prepare / validate / render subcommands
schemas/               Canonical JSON Schema definitions
skills/review-tour/    Standard Agent Skill (SKILL.md)
web/                   Vue 3 + TypeScript + Vite single-file UI
testdata/              Sample Go / TypeScript / TSX fixtures
```

## License

MIT
