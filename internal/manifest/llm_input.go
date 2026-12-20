package manifest

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	DefaultMaxExcerptLines = 80
	DefaultMaxExcerptChars = 4000
	DefaultMaxLineChars    = 400
	DefaultBatchSize       = 25
	DefaultMaxBatchChars   = 24000

	lineTruncatedSuffix = " ... [line truncated]"
)

// LLMInputOptions controls excerpt truncation and deterministic size-aware batch planning.
type LLMInputOptions struct {
	MaxExcerptLines int
	MaxExcerptChars int
	MaxLineChars    int
	BatchSize       int
	MaxBatchChars   int
}

func defaultConstraints() LLMConstraints {
	return LLMConstraints{
		AllowedChunkIDsOnly:    true,
		RequireAllChunks:       true,
		NoLineNumbers:          true,
		NoDuplicateChunks:      true,
		InferredCrossBatchOnly: true,
		FailOnBatchError:       true,
	}
}

// BuildLLMInput converts a Manifest into a line-number-free LLMInputBundle.
func BuildLLMInput(m Manifest, opts LLMInputOptions) LLMInputBundle {
	if opts.MaxExcerptLines <= 0 {
		opts.MaxExcerptLines = DefaultMaxExcerptLines
	}
	if opts.MaxExcerptChars <= 0 {
		opts.MaxExcerptChars = DefaultMaxExcerptChars
	}
	if opts.MaxLineChars <= 0 {
		opts.MaxLineChars = DefaultMaxLineChars
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.MaxBatchChars <= 0 {
		opts.MaxBatchChars = DefaultMaxBatchChars
	}

	langs := m.Repository.Languages
	if langs == nil {
		langs = []string{}
	}

	chunks := make([]LLMChunk, len(m.Chunks))
	for i, c := range m.Chunks {
		chunks[i] = buildLLMChunk(c, opts.MaxExcerptLines, opts.MaxExcerptChars, opts.MaxLineChars)
	}

	type batchGroup struct {
		chunks         []LLMChunk
		estimatedChars int
	}

	var groups []batchGroup
	var cur batchGroup
	for _, ch := range chunks {
		size := estimateChunkChars(ch)
		if len(cur.chunks) > 0 && (len(cur.chunks) >= opts.BatchSize || cur.estimatedChars+size > opts.MaxBatchChars) {
			groups = append(groups, cur)
			cur = batchGroup{}
		}
		cur.chunks = append(cur.chunks, ch)
		cur.estimatedChars += size
	}
	if len(cur.chunks) > 0 {
		groups = append(groups, cur)
	}

	constraints := defaultConstraints()
	index := LLMInput{
		SchemaVersion: SchemaVersion,
		Task:          "organize_code_review_tour",
		Repository:    LLMRepository{Languages: langs},
		Stats: LLMStats{
			FilesTotal:       m.Stats.FilesTotal,
			ChunksTotal:      m.Stats.ChunksTotal,
			BinaryFiles:      m.Stats.BinaryFiles,
			UnsupportedFiles: m.Stats.UnsupportedFiles,
		},
		Constraints: constraints,
		Batching: LLMBatching{
			TotalBatches:      len(groups),
			MaxChunksPerBatch: opts.BatchSize,
			MaxCharsPerBatch:  opts.MaxBatchChars,
			MaxExcerptLines:   opts.MaxExcerptLines,
			MaxExcerptChars:   opts.MaxExcerptChars,
			MaxLineChars:      optionalMaxLineChars(opts.MaxLineChars),
			Batches:           make([]LLMBatch, 0, len(groups)),
		},
	}

	if len(groups) <= 1 {
		index.Mode = LLMModeSingle
		if len(chunks) > 0 {
			index.Chunks = chunks
			ids := make([]string, len(groups[0].chunks))
			for i, ch := range groups[0].chunks {
				ids[i] = ch.ChunkID
			}
			index.Batching.Batches = []LLMBatch{{
				BatchIndex:     1,
				ChunkCount:     len(ids),
				EstimatedChars: groups[0].estimatedChars,
				ChunkIDs:       ids,
			}}
		}
		return LLMInputBundle{Index: index}
	}

	index.Mode = LLMModeBatched
	chunkIndex := make([]LLMChunkIndexEntry, 0, len(chunks))
	batchFiles := make([]LLMBatchFile, 0, len(groups))
	totalBatches := len(groups)

	for i, g := range groups {
		batchIdx := i + 1
		file := fmt.Sprintf("batches/batch_%03d.json", batchIdx)
		summaryFile := fmt.Sprintf("batch-summaries/batch_%03d.summary.json", batchIdx)
		ids := make([]string, len(g.chunks))
		for j, ch := range g.chunks {
			ids[j] = ch.ChunkID
			chunkIndex = append(chunkIndex, LLMChunkIndexEntry{
				ChunkID:        ch.ChunkID,
				BatchIndex:     batchIdx,
				Path:           ch.Path,
				OldPath:        ch.OldPath,
				Language:       ch.Language,
				Kind:           ch.Kind,
				Symbol:         ch.Symbol,
				ChangeType:     ch.ChangeType,
				MappingStatus:  ch.MappingStatus,
				IsBinary:       ch.IsBinary,
				Truncated:      ch.Truncated,
				TotalDiffLines: ch.TotalDiffLines,
				ExcerptChars:   ch.ExcerptChars,
			})
		}
		index.Batching.Batches = append(index.Batching.Batches, LLMBatch{
			BatchIndex:     batchIdx,
			File:           file,
			SummaryFile:    summaryFile,
			ChunkCount:     len(ids),
			EstimatedChars: g.estimatedChars,
			ChunkIDs:       ids,
		})
		batchFiles = append(batchFiles, LLMBatchFile{
			SchemaVersion:  SchemaVersion,
			Task:           "analyze_review_batch",
			BatchIndex:     batchIdx,
			TotalBatches:   totalBatches,
			SummaryFile:    summaryFile,
			ChunkCount:     len(ids),
			EstimatedChars: g.estimatedChars,
			ChunkIDs:       ids,
			Constraints:    constraints,
			Chunks:         g.chunks,
		})
	}
	index.ChunkIndex = chunkIndex
	return LLMInputBundle{Index: index, Batches: batchFiles}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// ValidateArtifactRelPath validates a relative artifact path (such as batch or summary files)
// across both Unix and Windows conventions and returns the cleaned slash-separated path.
func ValidateArtifactRelPath(rel string) (string, error) {
	if rel == "" {
		return "", fmt.Errorf("artifact path must not be empty")
	}
	if strings.ContainsRune(rel, 0) {
		return "", fmt.Errorf("artifact path %q contains NUL byte", rel)
	}
	if strings.ContainsRune(rel, '\\') {
		return "", fmt.Errorf("artifact path %q must not contain backslashes", rel)
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("artifact path %q must be relative", rel)
	}
	if strings.HasSuffix(rel, "/") {
		return "", fmt.Errorf("artifact path %q must not end with '/'", rel)
	}
	if len(rel) >= 2 && isASCIIAlpha(rel[0]) && rel[1] == ':' {
		return "", fmt.Errorf("artifact path %q must not include a Windows drive prefix", rel)
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == ".." {
			return "", fmt.Errorf("artifact path %q must not contain '..' segment", rel)
		}
	}
	cleaned := path.Clean(rel)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("artifact path %q is not a valid relative file path", rel)
	}
	if !fs.ValidPath(cleaned) {
		return "", fmt.Errorf("artifact path %q is not a valid fs path", rel)
	}
	return cleaned, nil
}

func optionalMaxLineChars(maxLineChars int) int {
	if maxLineChars == DefaultMaxLineChars {
		return 0
	}
	return maxLineChars
}

func effectiveMaxLineChars(b LLMBatching) int {
	if b.MaxLineChars > 0 {
		return b.MaxLineChars
	}
	return DefaultMaxLineChars
}

func buildLLMChunk(c Chunk, maxExcerptLines, maxExcerptChars, maxLineChars int) LLMChunk {
	excerpt, totalLines, excerptChars, truncated := buildExcerpt(
		c.DiffHunks, maxExcerptLines, maxExcerptChars, maxLineChars,
	)
	return LLMChunk{
		ChunkID:        c.ID,
		Path:           c.Path,
		OldPath:        c.OldPath,
		Language:       c.Language,
		Kind:           c.Kind,
		Symbol:         c.Symbol,
		ChangeType:     c.ChangeType,
		MappingStatus:  c.MappingStatus,
		IsBinary:       c.IsBinary,
		Truncated:      c.Truncated || truncated,
		TotalDiffLines: totalLines,
		ExcerptChars:   excerptChars,
		DiffExcerpt:    excerpt,
	}
}

func chunkIndexEntryAsLLMChunk(e LLMChunkIndexEntry) LLMChunk {
	return LLMChunk{
		ChunkID:        e.ChunkID,
		Path:           e.Path,
		OldPath:        e.OldPath,
		Language:       e.Language,
		Kind:           e.Kind,
		Symbol:         e.Symbol,
		ChangeType:     e.ChangeType,
		MappingStatus:  e.MappingStatus,
		IsBinary:       e.IsBinary,
		Truncated:      e.Truncated,
		TotalDiffLines: e.TotalDiffLines,
		ExcerptChars:   e.ExcerptChars,
	}
}

// ManifestProjection caches canonical LLMChunk projections and estimated sizes for a Manifest
// under a specific LLMBatching configuration so validation never recomputes excerpts per pass.
type ManifestProjection struct {
	canonicalByID map[string]LLMChunk
	charsByID     map[string]int
}

// NewManifestProjection precomputes the canonical LLMChunk projection for every chunk in m.
func NewManifestProjection(m Manifest, batching LLMBatching) (*ManifestProjection, error) {
	maxLineChars := effectiveMaxLineChars(batching)
	p := &ManifestProjection{
		canonicalByID: make(map[string]LLMChunk, len(m.Chunks)),
		charsByID:     make(map[string]int, len(m.Chunks)),
	}
	for _, c := range m.Chunks {
		if _, dup := p.canonicalByID[c.ID]; dup {
			return nil, fmt.Errorf("manifest contains duplicate chunk_id %q", c.ID)
		}
		canon := buildLLMChunk(c, batching.MaxExcerptLines, batching.MaxExcerptChars, maxLineChars)
		p.canonicalByID[c.ID] = canon
		p.charsByID[c.ID] = estimateChunkChars(canon)
	}
	return p, nil
}

// ValidateBatchFile verifies an LLMBatchFile against the cached canonical projection.
func (p *ManifestProjection) ValidateBatchFile(llm LLMInput, expectedBatch LLMBatch, bf LLMBatchFile) []string {
	var errs []string
	fileLabel := ""
	if expectedBatch.File != "" {
		fileLabel = fmt.Sprintf(" input file %q", expectedBatch.File)
	}
	addMismatch := func(field string, got, want any) {
		errs = append(errs, fmt.Sprintf("batch %d%s has %s %v, expected %v", expectedBatch.BatchIndex, fileLabel, field, got, want))
	}
	if bf.SchemaVersion != SchemaVersion {
		addMismatch("schema_version", fmt.Sprintf("%q", bf.SchemaVersion), fmt.Sprintf("%q", SchemaVersion))
	}
	if bf.Task != "analyze_review_batch" {
		addMismatch("task", fmt.Sprintf("%q", bf.Task), `"analyze_review_batch"`)
	}
	if bf.BatchIndex != expectedBatch.BatchIndex {
		addMismatch("batch_index", bf.BatchIndex, expectedBatch.BatchIndex)
	}
	if bf.TotalBatches != llm.Batching.TotalBatches {
		addMismatch("total_batches", bf.TotalBatches, llm.Batching.TotalBatches)
	}
	if bf.SummaryFile != expectedBatch.SummaryFile {
		addMismatch("summary_file", fmt.Sprintf("%q", bf.SummaryFile), fmt.Sprintf("%q", expectedBatch.SummaryFile))
	}
	if bf.ChunkCount != expectedBatch.ChunkCount {
		addMismatch("chunk_count", bf.ChunkCount, expectedBatch.ChunkCount)
	}
	if bf.EstimatedChars != expectedBatch.EstimatedChars {
		addMismatch("estimated_chars", bf.EstimatedChars, expectedBatch.EstimatedChars)
	}
	if diffs := compareLLMConstraints(llm.Constraints, bf.Constraints); len(diffs) > 0 {
		errs = append(errs, fmt.Sprintf("batch %d%s constraints mismatch with llm-input: %s", expectedBatch.BatchIndex, fileLabel, strings.Join(diffs, "; ")))
	}
	if len(bf.ChunkIDs) != len(expectedBatch.ChunkIDs) {
		errs = append(errs, fmt.Sprintf("batch %d%s has %d chunk_ids, expected %d", expectedBatch.BatchIndex, fileLabel, len(bf.ChunkIDs), len(expectedBatch.ChunkIDs)))
	} else {
		for j, id := range expectedBatch.ChunkIDs {
			if bf.ChunkIDs[j] != id {
				errs = append(errs, fmt.Sprintf("batch %d%s chunk_ids[%d] is %q, expected %q", expectedBatch.BatchIndex, fileLabel, j, bf.ChunkIDs[j], id))
			}
		}
	}
	if len(bf.Chunks) != len(expectedBatch.ChunkIDs) {
		errs = append(errs, fmt.Sprintf("batch %d%s has %d chunks, expected %d", expectedBatch.BatchIndex, fileLabel, len(bf.Chunks), len(expectedBatch.ChunkIDs)))
	} else {
		for j, id := range expectedBatch.ChunkIDs {
			if bf.Chunks[j].ChunkID != id {
				errs = append(errs, fmt.Sprintf("batch %d%s chunks[%d].chunk_id is %q, expected %q", expectedBatch.BatchIndex, fileLabel, j, bf.Chunks[j].ChunkID, id))
				continue
			}
			canon, ok := p.canonicalByID[id]
			if !ok {
				errs = append(errs, fmt.Sprintf("batch %d%s references unknown manifest chunk_id %q", expectedBatch.BatchIndex, fileLabel, id))
				continue
			}
			if diffs := compareLLMChunkFields(canon, bf.Chunks[j], true); len(diffs) > 0 {
				errs = append(errs, fmt.Sprintf("batch %d%s chunk %q content mismatch with manifest: %s", expectedBatch.BatchIndex, fileLabel, id, strings.Join(diffs, "; ")))
			}
		}
	}
	return errs
}

func checkField[T comparable](diffs *[]string, name string, got, want T) {
	if got != want {
		*diffs = append(*diffs, fmt.Sprintf("%s: got %v, expected %v", name, got, want))
	}
}

func compareLLMChunkFields(expected, actual LLMChunk, checkExcerpt bool) []string {
	var diffs []string
	checkField(&diffs, "chunk_id", actual.ChunkID, expected.ChunkID)
	checkField(&diffs, "path", actual.Path, expected.Path)
	checkField(&diffs, "old_path", actual.OldPath, expected.OldPath)
	checkField(&diffs, "language", actual.Language, expected.Language)
	checkField(&diffs, "kind", actual.Kind, expected.Kind)
	checkField(&diffs, "symbol", actual.Symbol, expected.Symbol)
	checkField(&diffs, "change_type", actual.ChangeType, expected.ChangeType)
	checkField(&diffs, "mapping_status", actual.MappingStatus, expected.MappingStatus)
	checkField(&diffs, "is_binary", actual.IsBinary, expected.IsBinary)
	checkField(&diffs, "truncated", actual.Truncated, expected.Truncated)
	checkField(&diffs, "total_diff_lines", actual.TotalDiffLines, expected.TotalDiffLines)
	checkField(&diffs, "excerpt_chars", actual.ExcerptChars, expected.ExcerptChars)
	if checkExcerpt {
		if len(actual.DiffExcerpt) != len(expected.DiffExcerpt) {
			diffs = append(diffs, fmt.Sprintf("diff_excerpt length: got %d, expected %d", len(actual.DiffExcerpt), len(expected.DiffExcerpt)))
		} else {
			for i := range expected.DiffExcerpt {
				if actual.DiffExcerpt[i] != expected.DiffExcerpt[i] {
					diffs = append(diffs, fmt.Sprintf("diff_excerpt[%d]: got {type:%q code:%q}, expected {type:%q code:%q}",
						i, actual.DiffExcerpt[i].Type, actual.DiffExcerpt[i].Code,
						expected.DiffExcerpt[i].Type, expected.DiffExcerpt[i].Code))
					break
				}
			}
		}
	}
	return diffs
}

func compareLLMConstraints(expected, actual LLMConstraints) []string {
	var diffs []string
	checkField(&diffs, "allowed_chunk_ids_only", actual.AllowedChunkIDsOnly, expected.AllowedChunkIDsOnly)
	checkField(&diffs, "require_all_chunks", actual.RequireAllChunks, expected.RequireAllChunks)
	checkField(&diffs, "no_line_numbers", actual.NoLineNumbers, expected.NoLineNumbers)
	checkField(&diffs, "no_duplicate_chunks", actual.NoDuplicateChunks, expected.NoDuplicateChunks)
	checkField(&diffs, "inferred_cross_batch_only", actual.InferredCrossBatchOnly, expected.InferredCrossBatchOnly)
	checkField(&diffs, "fail_on_batch_error", actual.FailOnBatchError, expected.FailOnBatchError)
	return diffs
}

// ValidateLLMChunkAgainstManifest verifies that an LLMChunk exactly matches the deterministic
// projection of the authoritative manifest Chunk under the given batching excerpt limits.
func ValidateLLMChunkAgainstManifest(expected Chunk, actual LLMChunk, batching LLMBatching) []string {
	canonical := buildLLMChunk(expected, batching.MaxExcerptLines, batching.MaxExcerptChars, effectiveMaxLineChars(batching))
	return compareLLMChunkFields(canonical, actual, true)
}

// ValidateBatchFileAgainstManifest verifies an LLMBatchFile's metadata, chunk order,
// and full chunk contents against the authoritative Manifest and LLMInput index.
func ValidateBatchFileAgainstManifest(m Manifest, llm LLMInput, expectedBatch LLMBatch, bf LLMBatchFile) []string {
	proj, err := NewManifestProjection(m, llm.Batching)
	if err != nil {
		return []string{err.Error()}
	}
	return proj.ValidateBatchFile(llm, expectedBatch, bf)
}

// ValidateLLMInputAgainstManifest deterministically validates an LLMInput index against a Manifest.
func ValidateLLMInputAgainstManifest(m Manifest, llm LLMInput) error {
	_, err := ValidateLLMInputWithProjection(m, llm)
	return err
}

// ValidateLLMInputWithProjection validates llm against m and returns the reusable ManifestProjection.
func ValidateLLMInputWithProjection(m Manifest, llm LLMInput) (*ManifestProjection, error) {
	if llm.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("invalid llm-input schema_version %q (expected %q)", llm.SchemaVersion, SchemaVersion)
	}
	if llm.Task != "organize_code_review_tour" {
		return nil, fmt.Errorf("invalid llm-input task %q (expected %q)", llm.Task, "organize_code_review_tour")
	}
	if llm.Mode != LLMModeSingle && llm.Mode != LLMModeBatched {
		return nil, fmt.Errorf("invalid llm-input mode %q", llm.Mode)
	}
	if llm.Stats.ChunksTotal != len(m.Chunks) {
		return nil, fmt.Errorf("stats.chunks_total (%d) does not match manifest chunks length (%d)", llm.Stats.ChunksTotal, len(m.Chunks))
	}
	if !slices.Equal(llm.Repository.Languages, m.Repository.Languages) {
		return nil, fmt.Errorf("repository.languages (%v) does not match manifest (%v)", llm.Repository.Languages, m.Repository.Languages)
	}
	if llm.Stats.FilesTotal != m.Stats.FilesTotal {
		return nil, fmt.Errorf("stats.files_total (%d) does not match manifest (%d)", llm.Stats.FilesTotal, m.Stats.FilesTotal)
	}
	if llm.Stats.BinaryFiles != m.Stats.BinaryFiles {
		return nil, fmt.Errorf("stats.binary_files (%d) does not match manifest (%d)", llm.Stats.BinaryFiles, m.Stats.BinaryFiles)
	}
	if llm.Stats.UnsupportedFiles != m.Stats.UnsupportedFiles {
		return nil, fmt.Errorf("stats.unsupported_files (%d) does not match manifest (%d)", llm.Stats.UnsupportedFiles, m.Stats.UnsupportedFiles)
	}
	if llm.Batching.MaxChunksPerBatch < 1 {
		return nil, fmt.Errorf("batching.max_chunks_per_batch must be >= 1, got %d", llm.Batching.MaxChunksPerBatch)
	}
	if llm.Batching.MaxCharsPerBatch < 1 {
		return nil, fmt.Errorf("batching.max_chars_per_batch must be >= 1, got %d", llm.Batching.MaxCharsPerBatch)
	}
	if llm.Batching.MaxExcerptLines < 1 {
		return nil, fmt.Errorf("batching.max_excerpt_lines must be >= 1, got %d", llm.Batching.MaxExcerptLines)
	}
	if llm.Batching.MaxExcerptChars < 1 {
		return nil, fmt.Errorf("batching.max_excerpt_chars must be >= 1, got %d", llm.Batching.MaxExcerptChars)
	}
	if llm.Batching.MaxLineChars < 0 {
		return nil, fmt.Errorf("batching.max_line_chars must be >= 0, got %d", llm.Batching.MaxLineChars)
	}
	if llm.Batching.TotalBatches != len(llm.Batching.Batches) {
		return nil, fmt.Errorf("total_batches (%d) does not match batches length (%d)", llm.Batching.TotalBatches, len(llm.Batching.Batches))
	}

	proj, err := NewManifestProjection(m, llm.Batching)
	if err != nil {
		return nil, err
	}

	assigned := make(map[string]int, len(m.Chunks))
	for i, b := range llm.Batching.Batches {
		if b.BatchIndex != i+1 {
			return nil, fmt.Errorf("batch at position %d has unexpected batch_index %d", i, b.BatchIndex)
		}
		if b.ChunkCount < 1 {
			return nil, fmt.Errorf("batch %d chunk_count must be >= 1, got %d", b.BatchIndex, b.ChunkCount)
		}
		if b.ChunkCount != len(b.ChunkIDs) {
			return nil, fmt.Errorf("batch %d chunk_count (%d) does not match chunk_ids length (%d)", b.BatchIndex, b.ChunkCount, len(b.ChunkIDs))
		}
		for _, id := range b.ChunkIDs {
			if _, ok := proj.canonicalByID[id]; !ok {
				return nil, fmt.Errorf("batch %d references unknown chunk_id %q", b.BatchIndex, id)
			}
			if prev, dup := assigned[id]; dup {
				return nil, fmt.Errorf("chunk_id %q assigned to multiple batches (%d and %d)", id, prev, b.BatchIndex)
			}
			assigned[id] = b.BatchIndex
		}
	}

	if err := checkAllChunksPresent(m.Chunks, assigned, "batches"); err != nil {
		return nil, err
	}

	if llm.Mode == LLMModeSingle {
		if len(llm.ChunkIndex) > 0 {
			return nil, fmt.Errorf("single mode must not populate chunk_index")
		}
		if len(m.Chunks) == 0 {
			if llm.Batching.TotalBatches != 0 {
				return nil, fmt.Errorf("single mode with 0 chunks must have total_batches 0, got %d", llm.Batching.TotalBatches)
			}
			if len(llm.Chunks) != 0 {
				return nil, fmt.Errorf("single mode with 0 chunks must have 0 inline chunks, got %d", len(llm.Chunks))
			}
		} else if llm.Batching.TotalBatches != 1 {
			return nil, fmt.Errorf("single mode with %d chunks must have total_batches 1, got %d", len(m.Chunks), llm.Batching.TotalBatches)
		}
		for _, b := range llm.Batching.Batches {
			if b.File != "" || b.SummaryFile != "" {
				return nil, fmt.Errorf("single mode batch %d must not set file or summary_file", b.BatchIndex)
			}
		}
		if len(llm.Chunks) != len(m.Chunks) {
			return nil, fmt.Errorf("single mode inline chunks length (%d) does not match manifest chunks (%d)", len(llm.Chunks), len(m.Chunks))
		}
		seenInline := make(map[string]struct{}, len(llm.Chunks))
		expectedChars := 0
		for i, ch := range llm.Chunks {
			canon, ok := proj.canonicalByID[ch.ChunkID]
			if !ok {
				return nil, fmt.Errorf("single mode inline chunks references unknown chunk_id %q", ch.ChunkID)
			}
			if _, dup := seenInline[ch.ChunkID]; dup {
				return nil, fmt.Errorf("single mode inline chunks contains duplicate chunk_id %q", ch.ChunkID)
			}
			seenInline[ch.ChunkID] = struct{}{}
			if len(m.Chunks) > 0 && ch.ChunkID != llm.Batching.Batches[0].ChunkIDs[i] {
				return nil, fmt.Errorf("single mode inline chunk at position %d (%q) does not match batch chunk_ids (%q)", i, ch.ChunkID, llm.Batching.Batches[0].ChunkIDs[i])
			}
			if diffs := compareLLMChunkFields(canon, ch, true); len(diffs) > 0 {
				return nil, fmt.Errorf("batch 1 chunk %q content mismatch with manifest: %s", ch.ChunkID, strings.Join(diffs, "; "))
			}
			expectedChars += proj.charsByID[ch.ChunkID]
		}
		if err := checkAllChunksPresent(m.Chunks, seenInline, "single mode inline chunks"); err != nil {
			return nil, err
		}
		if len(m.Chunks) > 0 && llm.Batching.Batches[0].EstimatedChars != expectedChars {
			return nil, fmt.Errorf("batch 1 estimated_chars (%d) does not match manifest projection (%d)", llm.Batching.Batches[0].EstimatedChars, expectedChars)
		}
		return proj, nil
	}

	// Batched mode validation.
	if len(llm.Chunks) > 0 {
		return nil, fmt.Errorf("batched mode global index must not contain full chunks")
	}
	if llm.Batching.TotalBatches < 1 {
		return nil, fmt.Errorf("batched mode must have at least 1 batch, got %d", llm.Batching.TotalBatches)
	}

	seenPaths := make(map[string]struct{}, len(llm.Batching.Batches)*2)
	for _, b := range llm.Batching.Batches {
		filePath, err := ValidateArtifactRelPath(b.File)
		if err != nil {
			return nil, fmt.Errorf("batch %d invalid file path: %w", b.BatchIndex, err)
		}
		summaryPath, err := ValidateArtifactRelPath(b.SummaryFile)
		if err != nil {
			return nil, fmt.Errorf("batch %d invalid summary_file path: %w", b.BatchIndex, err)
		}
		if filePath == summaryPath {
			return nil, fmt.Errorf("batch %d file and summary_file must differ (%q)", b.BatchIndex, filePath)
		}
		if _, dup := seenPaths[filePath]; dup {
			return nil, fmt.Errorf("duplicate artifact path %q across batches", filePath)
		}
		seenPaths[filePath] = struct{}{}
		if _, dup := seenPaths[summaryPath]; dup {
			return nil, fmt.Errorf("duplicate artifact path %q across batches", summaryPath)
		}
		seenPaths[summaryPath] = struct{}{}
	}

	if len(llm.ChunkIndex) != len(m.Chunks) {
		return nil, fmt.Errorf("batched mode chunk_index length (%d) does not match manifest chunks (%d)", len(llm.ChunkIndex), len(m.Chunks))
	}
	seenIndex := make(map[string]struct{}, len(llm.ChunkIndex))
	expectedBatchChars := make(map[int]int, len(llm.Batching.Batches))
	for _, e := range llm.ChunkIndex {
		canon, ok := proj.canonicalByID[e.ChunkID]
		if !ok {
			return nil, fmt.Errorf("chunk_index references unknown chunk_id %q", e.ChunkID)
		}
		if _, dup := seenIndex[e.ChunkID]; dup {
			return nil, fmt.Errorf("chunk_index contains duplicate chunk_id %q", e.ChunkID)
		}
		seenIndex[e.ChunkID] = struct{}{}
		if e.BatchIndex < 1 || e.BatchIndex > llm.Batching.TotalBatches || assigned[e.ChunkID] != e.BatchIndex {
			return nil, fmt.Errorf("chunk_index batch_index for %q (%d) disagrees with batch allocation (%d)", e.ChunkID, e.BatchIndex, assigned[e.ChunkID])
		}
		if diffs := compareLLMChunkFields(canon, chunkIndexEntryAsLLMChunk(e), false); len(diffs) > 0 {
			return nil, fmt.Errorf("batch %d chunk_index %q content mismatch with manifest: %s", e.BatchIndex, e.ChunkID, strings.Join(diffs, "; "))
		}
		expectedBatchChars[e.BatchIndex] += proj.charsByID[e.ChunkID]
	}
	if err := checkAllChunksPresent(m.Chunks, seenIndex, "chunk_index"); err != nil {
		return nil, err
	}
	for _, b := range llm.Batching.Batches {
		if b.EstimatedChars != expectedBatchChars[b.BatchIndex] {
			return nil, fmt.Errorf("batch %d estimated_chars (%d) does not match manifest projection (%d)", b.BatchIndex, b.EstimatedChars, expectedBatchChars[b.BatchIndex])
		}
	}
	return proj, nil
}

func checkAllChunksPresent[V any](chunks []Chunk, seen map[string]V, label string) error {
	var missing []string
	for _, c := range chunks {
		if _, ok := seen[c.ID]; !ok {
			missing = append(missing, c.ID)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("manifest chunk_ids missing from %s: %v", label, missing)
	}
	return nil
}

// ValidateBatchAllocation verifies that every manifest chunk is assigned to exactly one batch,
// no duplicates or unknown IDs exist, and batched mode never embeds full excerpts in the global index.
func ValidateBatchAllocation(m Manifest, bundle LLMInputBundle) error {
	proj, err := ValidateLLMInputWithProjection(m, bundle.Index)
	if err != nil {
		return err
	}
	idx := bundle.Index
	if idx.Mode == LLMModeSingle {
		if len(bundle.Batches) > 0 {
			return fmt.Errorf("single mode must not emit separate batch files")
		}
		return nil
	}
	if len(bundle.Batches) != idx.Batching.TotalBatches {
		return fmt.Errorf("batch files count (%d) does not match total_batches (%d)", len(bundle.Batches), idx.Batching.TotalBatches)
	}
	for i, bf := range bundle.Batches {
		if errs := proj.ValidateBatchFile(idx, idx.Batching.Batches[i], bf); len(errs) > 0 {
			return fmt.Errorf("%s", errs[0])
		}
	}
	return nil
}

// truncateLine truncates a single line on UTF-8 rune boundaries.
func truncateLine(code string, maxRunes int) (string, bool) {
	if maxRunes <= 0 || utf8.RuneCountInString(code) <= maxRunes {
		return code, false
	}
	suffixRunes := utf8.RuneCountInString(lineTruncatedSuffix)
	keep := maxRunes - suffixRunes
	if keep <= 0 {
		return takeRunes(code, maxRunes), true
	}
	return takeRunes(code, keep) + lineTruncatedSuffix, true
}

func takeRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func buildExcerpt(hunks []DiffHunk, maxLines, maxChars, maxLineChars int) (excerpt []LLMDiffLine, totalLines int, excerptChars int, truncated bool) {
	type indexedLine struct {
		line      LLMDiffLine
		synthetic bool
	}
	all := make([]indexedLine, 0)
	anyLineTruncated := false
	for i, h := range hunks {
		if i > 0 {
			all = append(all, indexedLine{line: LLMDiffLine{Type: "context", Code: "..."}, synthetic: true})
		}
		for _, l := range h.Lines {
			code, lineCut := truncateLine(l.Code, maxLineChars)
			if lineCut {
				anyLineTruncated = true
			}
			all = append(all, indexedLine{line: LLMDiffLine{Type: l.Type, Code: code}})
			totalLines++
		}
	}

	allRunes := 0
	for _, il := range all {
		allRunes += utf8.RuneCountInString(il.line.Code)
	}
	if len(all) <= maxLines && allRunes <= maxChars {
		out := make([]LLMDiffLine, len(all))
		for i, il := range all {
			out[i] = il.line
		}
		return out, totalLines, allRunes, anyLineTruncated
	}

	// Keep head and tail lines within both line and rune budgets, strictly partitioning
	// all into [0:headKept], [headKept:tailStart] (omitted), and [tailStart:len(all)].
	truncated = true
	if maxLines <= 1 {
		code := all[0].line.Code
		if utf8.RuneCountInString(code) > maxChars {
			code, _ = truncateLine(code, maxChars)
		}
		out := []LLMDiffLine{{Type: all[0].line.Type, Code: code}}
		return out, totalLines, countRunes(out), true
	}

	headLimit := max(maxLines*2/3, 1)
	if headLimit >= maxLines {
		headLimit = maxLines - 1
	}
	tailLimit := max(maxLines-headLimit-1, 0)
	if headLimit >= len(all) {
		headLimit = len(all) - 1
		tailLimit = 0
	}

	headBudget := max(maxChars*2/3, 1)
	out := make([]LLMDiffLine, 0, maxLines)
	usedChars := 0
	for i := 0; i < headLimit && i < len(all); i++ {
		code := all[i].line.Code
		rc := utf8.RuneCountInString(code)
		if i == 0 && rc > headBudget {
			code, _ = truncateLine(code, headBudget)
			rc = utf8.RuneCountInString(code)
		} else if usedChars+rc > headBudget && i > 0 {
			break
		}
		out = append(out, LLMDiffLine{Type: all[i].line.Type, Code: code})
		usedChars += rc
	}
	headKept := len(out)

	// Walk backward contiguously so tailStart == len(all) - len(tailRev) always holds.
	var tailRev []LLMDiffLine
	markerReserve := utf8.RuneCountInString("... [excerpt truncated: 99999 diff lines omitted] ...")
	remChars := maxChars - usedChars
	if tailLimit > 0 && remChars > markerReserve {
		tailBudget := remChars - markerReserve
		tailUsed := 0
		for i := len(all) - 1; i >= headKept && len(tailRev) < tailLimit; i-- {
			rc := utf8.RuneCountInString(all[i].line.Code)
			if tailUsed+rc > tailBudget {
				break
			}
			tailRev = append(tailRev, all[i].line)
			tailUsed += rc
		}
	}

	tailStart := len(all) - len(tailRev)
	omittedReal := 0
	for i := headKept; i < tailStart; i++ {
		if !all[i].synthetic {
			omittedReal++
		}
	}
	if omittedReal > 0 {
		out = append(out, LLMDiffLine{
			Type: "context",
			Code: fmt.Sprintf("... [excerpt truncated: %d diff lines omitted] ...", omittedReal),
		})
	}
	for _, t := range slices.Backward(tailRev) {
		out = append(out, t)
	}
	return out, totalLines, countRunes(out), truncated
}

func countRunes(lines []LLMDiffLine) int {
	n := 0
	for _, l := range lines {
		n += utf8.RuneCountInString(l.Code)
	}
	return n
}

// estimateChunkChars computes a deterministic payload-size estimate for batch packing
// without claiming characters equal tokens.
func estimateChunkChars(c LLMChunk) int {
	n := 120 + len(c.ChunkID) + len(c.Path) + len(c.OldPath) + len(c.Language) + len(c.Kind) + len(c.Symbol) + len(c.ChangeType)
	for _, l := range c.DiffExcerpt {
		n += len(l.Code) + 25
	}
	return n
}
