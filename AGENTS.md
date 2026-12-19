# AGENTS.md

## Project Overview

- **CodeTour** is a local Go CLI (`codetour`) + Agent Skill (`skills/review-tour/SKILL.md`) that turns Git diffs into an offline, single-file interactive code review report (`report.html`).
- **Stack**: Go 1.27 (`go/parser`, Tree-sitter TS/TSX via CGO, `jsonschema/v6`, `go:embed`); Vue 3 + TypeScript + Vite (`vite-plugin-singlefile`, `highlight.js`, Vitest) embedded at `internal/report/dist/index.html`.
- **Workflow**: `codetour prepare` (Git diff + AST chunking -> `snapshot.json`, `manifest.json`, `llm-input.json`, optional `batches/*.json`) -> agent semantic grouping (single-pass or 2-stage `batch-summaries/*.summary.json` -> `tour.json`) -> `codetour validate` -> `codetour render`.

## Architecture & Invariants

- **Deterministic Source of Truth**: `internal/parser` (`go/parser` for Go; Tree-sitter for TS/TSX), `internal/chunk`, and `internal/manifest` exclusively own `chunk_id` (`c_0001`+), symbols, `mapping_status` (`exact`/`fallback`/`unavailable`), and `location` line spans.
- **Zero LLM Locations/IDs**: `llm-input.json` and `batches/batch_NNN.json` omit line numbers (`no_line_numbers: true`). Never let LLMs invent `chunk_id`s, source line ranges, or editor URLs.
- **Editor Deep Links**: `internal/editor.BuildLinks` derives `vscode://` and `cursor://` links solely from `snapshot.RepoRoot` + `manifest.Chunk.Location.New`, returning `nil` when `mapping_status == "unavailable"` or `Location.New == nil` (deleted or stale chunks).
- **No Silent Drops**: Binary files, oversized files (`>2 MiB`), unsupported languages, rename-only/empty files, and AST parse errors must degrade explicitly to `file`/`hunk`/`module` fallback or `unavailable` chunks.
- **100% Tour Coverage & Grounded Evidence**: `internal/tour.Validate` requires every manifest `chunk_id` to appear in **exactly one** `section` (no missing, unknown, or duplicate `chunk_id`s; unique `section_id`/`risk_id`). Every `risk` must cite >=1 valid manifest `chunk_id`; `questions[].chunk_ids` must reference valid manifest chunks only.
- **Batched Analysis Invariants**: Each Stage 1 `batch-summaries/*.summary.json` must cover 100% of its assigned chunks with `status: "completed"` (fail fast on `"failed"`), and every `related_chunks_inferred` entry must set `"basis": "inferred"`.
- **Strict JSON & Schema Gate**: Parse artifacts only via `schema.DecodeStrictJSON` (rejects unknown fields, trailing content, duplicate keys at any depth) alongside embedded Draft 2020-12 schemas (`schemas/*.schema.json`, `additionalProperties: false`).
- **Cross-Artifact & Path Safety**: Both `validate` and `render` must fail closed on `manifest`/`llm-input`/batch projection mismatches and unsafe or non-regular artifact paths (`ValidateArtifactRelPath` + `os.Root`).
- **Stale Snapshot Protection**: `codetour render` checks `snapshot.json` (HEAD + SHA-256 file fingerprints) and refuses stale snapshots unless `--allow-stale` is set, which marks affected chunks `unavailable` and strips their editor links.
- **Offline & XSS-Safe Rendering**: `internal/report.Render` must keep `report.html` free of external URLs and escape `__CODETOUR_DATA__` against `</`, `<!--`, `\u2028`, and `\u2029`.

## Development Guidelines

- Prefer minimal, localized edits matching existing Go 1.27 and Vue 3 Composition API conventions; avoid unnecessary abstractions, compatibility shims, or new dependencies.
- **Contract Lockstep**: When changing artifact contracts, update Go structs (`internal/manifest`, `internal/tour`, `internal/report`), `schemas/*.schema.json`, `web/src/types/report.ts`, and `skills/review-tour/SKILL.md` together.
- **Go**: Keep `internal/` package boundaries clean; use `schema.DecodeStrictJSON` for JSON artifacts and `git.SafeJoin` / `os.Root` for filesystem paths.
- **Web (`web/`)**: Respect strict TypeScript (`strict`, `noUnusedLocals`, `noUnusedParameters`), preserve `<script id="codetour-data" type="application/json">__CODETOUR_DATA__</script>`, and add no external CDN/runtime requests. Never hand-edit `internal/report/dist/index.html`; rebuild and commit it via `make web-build`.

## Testing

- No CI workflow exists in this repository; local verification is required before completion.
- **Toolchain**: Go 1.27+ with `CGO_ENABLED=1` and a C11 compiler (`clang`/`gcc`) is required to build/test `internal/parser/typescript` (Tree-sitter C grammars). Node.js (`make web-install`) is only needed when editing `web/`.
- **Commands**:
  - Go-only changes: `make vet test build` (`go vet ./...`, `go test -v ./...`, `go build -o codetour ./cmd/codetour`).
  - Full verification: `make check` (runs `web-test`, `web-build`, `vet`, `test`, `build`).
  - **Typecheck caveat**: `make check` does **not** run TypeScript type-checking (`vite build` skips `vue-tsc`). For any `web/` change, also run `cd web && npm run typecheck`.

## Multi-Agent Workflow

- Split work along module/file boundaries (e.g., Go packages, `schemas/`, `web/`, `skills/review-tour/`); **never edit the same file concurrently across parallel agents**.
- Freeze shared interfaces and schemas (Go artifact/payload structs, `schemas/*.schema.json`, `web/src/types/report.ts`) before fanning out parallel edits.
- Subagents own changes and targeted tests within their assigned files; the main/coordinator agent owns integration, rebuilding `internal/report/dist/index.html` when `web/` changes, and running final verification.

## Git & Commits

- **Mandatory**: All agents MUST use **Conventional Commits**. Never mimic non-conforming historical commits in this repo; untyped commits are prohibited.
- **Format**: `<type>(<scope>): <description>` (`<scope>` optional, e.g., `cli`, `chunk`, `manifest`, `tour`, `schema`, `parser`, `report`, `web`, `skill`, `docs`).
- **Allowed types**: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.
- **Subject rules**: Use lowercase imperative phrasing, keep it concise, and omit a trailing period.
- **Breaking changes**: Append `!` after `<type>` or `(<scope>)` (e.g., `feat(schema)!: ...`) and/or add a `BREAKING CHANGE: <detail>` footer.
- **Examples**:
  - `feat(chunk): split mixed hunks across deleted AST nodes`
  - `fix(tour): reject duplicate chunk_id across sections`
  - `docs: add root AGENTS.md repository guidelines`
  - `feat(schema)!: require batch_index in batched chunk_index`
