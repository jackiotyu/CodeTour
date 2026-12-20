# CodeTour Formal Invariants Catalog

This document catalogs CodeTour's core explicit and implicit invariants across every package: either a proof sketch (when the code guarantees it) or the exact counterexample discovered, the fix applied, and the property test enforcing it.

---

## 1. Report Rendering & XSS Safety (`internal/report`)

- **I1.1 (Placeholder Isolation)**: `Render(p)` must replace only `<script id="codetour-data" type="application/json">__CODETOUR_DATA__</script>` and leave all other occurrences of `__CODETOUR_DATA__` (notably the JS sentinel in `web/src/utils/data.ts`) untouched.
  - **Counterexample found**: Previously `strings.Replace(templateHTML, "__CODETOUR_DATA__", safe, 1)` replaced byte 74,505 inside minified JS instead of byte 155,011 inside the `<script>` tag, corrupting the app bundle.
  - **Fix**: Exact tag match + `strings.Count(templateHTML, dataScriptTag) == 1` assertion in [render.go](file:///Users/jack/project/CodeTour/internal/report/render.go).
  - **Property test**: `TestPropertyRenderRoundTripAndXSSSafety` in [render_prop_test.go](file:///Users/jack/project/CodeTour/internal/report/render_prop_test.go).

- **I1.2 (Valid JSON + No Script Breakout)**: The text inside `<script id="codetour-data" type="application/json">...</script>` must be valid RFC 8259 JSON, round-trip back to the input `Payload`, and never contain unescaped `</`, `<!--`, `\u2028`, or `\u2029`.
  - **Counterexample found**: `<!--` was previously escaped as `<\!--`, which is invalid JSON.
  - **Fix**: Escape `</` → `\u003c/` and `<!--` → `\u003c!--`.
  - **Property test**: `TestPropertyRenderRoundTripAndXSSSafety`.

---

## 2. Diff Parsing (`internal/diff`)

- **I2.1 (Prefix-Exact Path Parsing)**: `--- a/<p>` strips only `a/` and `+++ b/<p>` strips only `b/`.
  - **Counterexample found**: Sequential stripping of `a/` then `b/` corrupted `--- a/b/main.go` to `OldPath = "main.go"`.
  - **Fix**: Prefix-parameterized `parseMarkerPath(raw, prefix)` in [parser.go](file:///Users/jack/project/CodeTour/internal/diff/parser.go).
  - **Property test**: `TestPropertyParseDiffPathsAndBlankContextLines` in [parser_prop_test.go](file:///Users/jack/project/CodeTour/internal/diff/parser_prop_test.go).

- **I2.2 (Symmetric Header Split with Spaces / `" b/"`)**: Unquoted `diff --git a/<P> b/<P>` must recover `<P>` verbatim even when `<P>` contains spaces or `" b/"`.
  - **Counterexample found**: `strings.Index(s, " b/")` split on the embedded `" b/"` inside the path.
  - **Fix**: Symmetric midpoint check in `parseDiffGitHeader`.
  - **Property test**: `TestPropertyParseDiffPathsAndBlankContextLines`.

- **I2.3 (Blank Context Line Conservation)**: Empty lines within a hunk's `(OldCount, NewCount)` bounds must be recorded as blank context lines so subsequent `OldLine`/`NewLine` numbers never drift.
  - **Fix**: Track `oldSeen` and `newSeen` counters in `diff.Parse`.
  - **Property test**: `TestPropertyParseDiffPathsAndBlankContextLines`.

---

## 3. AST Chunking & Manifest Determinism (`internal/chunk`, `internal/parser`)

- **I3.1 (No Dropped Go Methods in Pure-Add/Pure-Delete Hunks)**: Go methods with receiver types must not be dropped when splitting pure addition or pure deletion hunks.
  - **Counterexample found**: `splitPureHunkByAST` skipped all `n.Parent != ""` nodes; Go methods set `Parent: recv` even though Go `struct` nodes do not enclose method bodies.
  - **Fix**: `selectTopLevelNodes` skips a node only when `n.Parent != "" && n.EndLine <= maxEnd` (spatiotemporal enclosure).
  - **Property test**: `TestPropertyGoMethodsPreservedInNewAndDeletedFiles` in [builder_prop_test.go](file:///Users/jack/project/CodeTour/internal/chunk/builder_prop_test.go).

- **I3.2 (Multi-Node Deletion Splitting)**: Removing 2+ functions in a single hunk with `-U3` context lines must split across old AST nodes rather than attributing all deleted lines to one smallest node.
  - **Fix**: `splitDeletionHunkByAST` in [builder.go](file:///Users/jack/project/CodeTour/internal/chunk/builder.go).
  - **Property test**: `TestPropertyMultiNodeDeletionWithContextSplitsCleanly`.

- **I3.3 (Sequential IDs, Stats Conservation, Deleted `New == nil`)**:
  - $\forall i \in [0, |C|): C[i].\text{ID} = \text{fmt}(\text{"c\_\%04d"}, i+1)$.
  - `ExactChunks + FallbackChunks + UnavailableChunks == ChunksTotal == len(Chunks)`.
  - Every chunk with `ChangeType == "deleted"` and no matching node in `newAST` has `MappingStatus == "unavailable"` and `Location.New == nil`.
  - **Proof sketch**: Single final pass assigns IDs and counts `MappingStatus` directly from the finalized `builtChunks` slice; deleted branches construct `ChunkLocation{Old: ...}` with `New: nil`.

---

## 4. Strict JSON & Schema Gate (`internal/schema`)

- **I4.1 (No `null` for Struct Targets)**: `DecodeStrictJSON([]byte("null"), &structVal)` must fail.
  - **Counterexample found**: `encoding/json` silently succeeds on `null` into a struct pointer.
  - **Fix**: Explicit `null` check when `isStructPointer(dst)` in [strict_json.go](file:///Users/jack/project/CodeTour/internal/schema/strict_json.go).

- **I4.2 (No Exact or ASCII Case-Colliding Duplicate Keys)**: Within any single JSON object at any depth, both `"k"`+`"k"` and `"k"`+`"K"` must be rejected.
  - **Counterexample found**: Go's `encoding/json` matches struct fields case-insensitively, so `{"status":"completed","Status":"failed"}` bypassed case-sensitive duplicate-key checks.
  - **Fix**: Fast zero-reflection `jsonScanner` checks both exact keys and `asciiLower(key)`.
  - **Property test**: `TestPropertyDecodeStrictJSON`, `TestPropertyCaseCollisionAcrossAllSchemaValidators` in [strict_json_prop_test.go](file:///Users/jack/project/CodeTour/internal/schema/strict_json_prop_test.go).

---

## 5. LLM Projection, Excerpts & Path Safety (`internal/manifest`, `internal/editor`)

- **I5.1 (Contiguous Excerpt Partition & Exact Line Budget)**: `buildExcerpt` must strictly partition `all` into `[0:headKept]`, `[headKept:tailStart]` (omitted), and `[tailStart:len(all)]`, never exceed `maxLines`, count only real diff lines (not synthetic `"..."` inter-hunk separators) in the omission marker, and emit valid UTF-8.
  - **Counterexample found**: Skipping an oversized trailing line when `len(tailRev) == 0` broke `tailStart := len(all) - len(tailRev)` and silently dropped final lines.
  - **Fix**: `break` immediately on budget overflow in `buildExcerpt` + `maxLines <= 1` guard + `synthetic` flag on inter-hunk markers.
  - **Property test**: `TestPropertyBuildExcerptBoundsAndContiguity` in [llm_input_prop_test.go](file:///Users/jack/project/CodeTour/internal/manifest/llm_input_prop_test.go).

- **I5.2 (Projection Bijection & Metadata Fidelity)**: Every `chunk_id` in `manifest.Chunks` appears in exactly one batch, `estimated_chars`, `stats`, `languages`, and all 6 `constraints` flags match deterministically across `llm-input.json` and `batches/batch_NNN.json`.
  - **Property test**: `TestPropertyBuildAndValidateLLMInput`.

- **I5.3 (Safe Relative Paths & Editor Links)**: `ValidateArtifactRelPath` rejects empty strings, NUL bytes, backslashes, leading `/`, trailing `/`, Windows drive prefixes, `..` segments, and invalid `io/fs` paths, and is idempotent on accepted paths. `editor.BuildLinks` gates `c.Location.New.Path` through `ValidateArtifactRelPath` and returns `nil` on failure or `unavailable` status.
  - **Property tests**: `TestPropertyValidateArtifactRelPathSafety`, `TestPropertyBuildLinksRejectsUnsafePathsAndUnavailable`.

---

## 6. Tour & Batch Summary Validation (`internal/tour`, `internal/cli`)

- **I6.1 (Tour Bijection & Grounded Evidence)**: Every manifest `chunk_id` appears in exactly one section; `section_id`, `risk_id`, and non-empty `question_id` are unique; every `risk` cites >=1 valid manifest `chunk_id`.
  - **Counterexample found**: Duplicate non-empty `question_id`s were previously accepted.
  - **Fix**: `seenQuestions` check in [validate.go](file:///Users/jack/project/CodeTour/internal/tour/validate.go).
  - **Property test**: `TestPropertyTourValidateBijectionAndDuplicateQuestionID`.

- **I6.2 (Fail-Closed Batched Validation & Manifest Schema Gate)**: Every Stage 1 summary must have `status: "completed"` and 100% coverage of its assigned chunks. CLI `validate` and `render` must validate `manifest.json` against `chunk-manifest.schema.json`.
  - **Property test**: `TestPropertyBatchedArtifactsRoundTripAndTamperRejection`.

- **I6.3 (Freshness & `--allow-stale` Consistency)**: `CheckFreshness` checks `HEAD`, `BaseRef` (when `scope == "base"`), and every snapshotted file fingerprint. Under `--allow-stale`, `HEAD` or `BaseRef` drift invalidates all chunks and recomputes `m.Stats` (`ExactChunks`/`FallbackChunks`/`UnavailableChunks`).

---

## Residual Assumptions
- Filesystem contents are assumed not to change concurrently between `CheckFreshness` and the end of `render`.
- `git cat-file --batch` assumes standard Git CLI protocol framing (header line, `<size>` bytes, single LF).
- Property tests use deterministic PRNG seeds (`math/rand/v2`) for reproducible CI failures.
