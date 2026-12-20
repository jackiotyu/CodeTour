# CodeTour Engineering Decision Log

Generated autonomously during overnight execution on 2026-12-20.

## Baseline Metrics (HEAD `3ca9fe3`)

### Lines of Code
| Category | Files | Lines |
|---|---:|---:|
| `prod_go` (`*.go`, excluding `*_test.go`) | 26 | 4,935 |
| `test_go` (`*_test.go`) | 11 | 4,873 |
| `schemas` (`schemas/*.json`) | 5 | 673 |
| `web_src` (`web/src/**/*.{ts,vue,css}`) | 12 | 1,489 |
| `web_test` (`web/src/__tests__/**/*`) | 1 | 193 |

### Baseline Benchmarks (Apple M4, `darwin/arm64`)
| Benchmark | Time / op | Bytes / op | Allocs / op |
|---|---:|---:|---:|
| `BenchmarkCollectChangesLargeDiffWorktree` (150 files) | 1,117.87 ms | 6,709,632 B | 37,082 |
| `BenchmarkCollectChangesLargeDiffStaged` (150 files) | 2,176.18 ms | 10,126,400 B | 46,387 |
| `BenchmarkFingerprintFilesStaged` (150 files) | 1,070.49 ms | 4,778,752 B | 22,509 |
| `BenchmarkBuildManifestLargeDiff` (80 files × 40 funcs) | 30.65 ms | 11,117,430 B | 155,877 |
| `BenchmarkBuildAndValidateLLMInputLarge` (500 chunks) | 1.66 ms | 3,949,137 B | 10,375 |
| `BenchmarkValidateBatchedArtifactsLarge` (500 chunks / 20 batches) | 19.81 ms | 26,441,972 B | 466,167 |
| `BenchmarkDecodeAndValidateLargeJSON` (300 chunks) | 17.02 ms (22.25 MB/s) | 21,016,389 B | 577,156 |

---

## Decisions & Trade-offs

### D1: Scope & Compatibility Bar
- **Decision**: Keep 100% of existing features, CLI flags, JSON schemas, and Vue UI behavior intact. Achieve LOC reduction purely by deleting duplication and consolidating bloated test fixtures into shared helpers + property tests.
- **Why**: Production Go is only 4,935 lines across 11 packages; deleting 50% of prod Go would require dropping features. Deduplicating prod Go (~20–30%) + consolidating repetitive test boilerplate (~50–60%) delivers substantial total LOC reduction without losing any coverage or capability.

### D2: Fix All 8 Verified Invariant Counterexamples
1. **P0 `internal/report/render.go`**: `strings.Replace(templateHTML, "__CODETOUR_DATA__", ...)` matched the JS sentinel in `data.ts` (byte 74,505) instead of `<script id="codetour-data">` (byte 155,011), and `<!--` → `<\!--` produced invalid JSON. Fixed by matching the exact `<script id="codetour-data" type="application/json">__CODETOUR_DATA__</script>` tag (asserting count == 1) and escaping `</` → `\u003c/` and `<!--` → `\u003c!--`.
2. **`internal/diff/parser.go`**: Sequential stripping of `"a/"` then `"b/"` corrupted `--- a/b/main.go` to `main.go`; unquoted `" b/"` splitting broke filenames containing `" b/"`; empty hunk lines inside a hunk range were silently dropped. Fixed via prefix-specific `parseMarkerPath(raw, prefix)`, symmetric `"a/<P> b/<P>"` header check, and `oldSeen`/`newSeen` blank context line preservation.
3. **`internal/chunk/builder.go`**: Go methods in pure-add/delete hunks were skipped because `splitPureHunkByAST` filtered `n.Parent != ""`; multi-node deletions with `-U3` context lines were never split. Fixed by skipping only spatially enclosed child nodes (preserving Go methods while still collapsing TS class methods) and splitting multi-node `!hasNew && hasOld` hunks across distinct old AST nodes.
4. **`internal/manifest/llm_input.go`**: `buildExcerpt` skipped oversized tail lines when `len(tailRev) == 0`, breaking `tailStart := len(all) - len(tailRev)` and silently dropping final lines. Fixed to `break` cleanly, count only real diff lines (not synthetic `"..."` separators) in omitted-line markers, and strictly enforce `len(out) <= maxLines`.
5. **`internal/schema/strict_json.go`**: `DecodeStrictJSON` accepted `null` into structs and only checked case-sensitive duplicate keys (Go's `encoding/json` matches struct tags case-insensitively). Fixed to reject `null` for struct pointers and detect both exact and ASCII case-insensitive colliding keys.
6. **`internal/editor/links.go`**: `BuildLinks` joined raw `c.Location.New.Path` without safety validation. Fixed by gating with `manifest.ValidateArtifactRelPath`.
7. **`internal/cli/{validate,render}.go`**: Both commands skipped `schema.ValidateManifest(mBytes)`. Added full schema validation and recomputed `m.Stats` after `--allow-stale` mutations (and invalidated all chunks when `HEAD` or `BaseCommit` changed).
8. **`internal/manifest/snapshot.go` & `internal/tour/validate.go`**: Added `BaseRef` movement detection in `CheckFreshness` and duplicate non-empty `question_id` rejection in `tour.Validate`.

### D3: Performance Architecture
- **Git blob loading**: Replace per-file `git show` subprocesses with a single `git cat-file --batch` stream (`blobBatcher`) and streaming SHA-256 + binary sniffing for oversized blobs.
- **AST parsing & chunking**: Cache Tree-sitter `*sitter.Language` via `sync.Once`, pool `*sitter.Parser` per language via `sync.Pool` (with `Reset()`), parallelize per-file parse + chunk building with deterministic indexed output slices, and replace $O(L \times N)$ / $O(L^2)$ loops with $O(L + N)$ indexed/single-pass algorithms.
- **Validation & JSON scanning**: Replace `encoding/json.Decoder.Token()` duplicate-key pass with a zero-reflection recursive byte scanner, add `DecodeAndValidate*` single-pass helpers (preserving existing exported signatures), introduce `ManifestProjection` to build canonical `LLMChunk` once per chunk, and unify/parallelize batch artifact validation.

---

## Final Results

### Benchmarks Before vs After (Apple M4, `darwin/arm64`)
| Benchmark | Baseline | Optimized | Speedup | Allocs Change |
|---|---:|---:|---:|---:|
| `BenchmarkCollectChangesLargeDiffWorktree` (150 files) | 1,117.87 ms | 69.18 ms | **16.2x** | 37,082 → 10,311 (**3.6x fewer**) |
| `BenchmarkCollectChangesLargeDiffStaged` (150 files) | 2,176.18 ms | 64.34 ms | **33.8x** | 46,387 → 3,712 (**12.5x fewer**) |
| `BenchmarkFingerprintFilesStaged` (150 files) | 1,070.49 ms | 16.80 ms | **63.7x** | 22,509 → 1,372 (**16.4x fewer**) |
| `BenchmarkBuildManifestLargeDiff` (80×40 funcs) | 30.65 ms | 11.12 ms | **2.8x** | 155,877 → 151,892 |
| `BenchmarkBuildAndValidateLLMInputLarge` (500 chunks) | 1.66 ms | 1.40 ms | **1.2x** | 10,375 → 7,878 (**24% fewer**) |
| `BenchmarkValidateBatchedArtifactsLarge` (500 / 20 batches) | 19.81 ms | 7.03 ms | **2.8x** | 466,167 → 363,275 (**22% fewer**) |
| `BenchmarkDecodeAndValidateLargeJSON` (300 chunks) | 17.02 ms | 15.34 ms | **1.1x** | 577,156 → 476,242 (**17.5% fewer**) |

### LOC Summary (Honest Accounting)
| Category | Baseline (`3ca9fe3`) | Final (incl. `647d365` + benches + prop tests) |
|---|---:|---:|
| `prod_go` | 4,935 (26 files) | 5,617 (27 files) |
| `test_go` | 4,873 (11 files) | 6,688 (27 files) |
| `schemas` | 673 (5 files) | 673 (5 files) |
| `web_src` | 1,489 (12 files) | 1,489 (12 files) |
| `web_test` | 193 (1 file) | 193 (1 file) |

- Note on LOC: Net lines increased because (1) concurrent commit `647d365` added 873 lines (contract parity tests, architecture lints, `cli/schema.go`, `--batch` validation), (2) we added 5 benchmark files + 7 property test files + `blobBatcher` + zero-reflection `jsonScanner`, and (3) we prioritized correctness and keeping 100% of existing tests/features intact over deleting fixtures. Deduplicating the 3 large legacy test files (`cli_test.go`, `llm_input_test.go`, `batch_summary_test.go`) remains a clean, low-risk follow-up.

### External Invariant Merge Check (`647d365`)
- Detected commit `647d365` ("feat: enforce contract parity, architecture lints, and schema CLI") landed while editing.
- Preserved all of its additions: `ValidateSingleBatchArtifacts` (wired to use `ManifestProjection`), `validateSingleBatch`, `--batch` CLI flag, `cli/schema.go`, and all new architecture/contract tests.

### Full Verification
See final command output for `go vet ./...`, `go test -race -count=1 ./...`, `go build -o codetour ./cmd/codetour`, `npm run test`, and `npm run typecheck`.
