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
// Small diffs stay in a single llm-input.json with Chunks inline.
// Larger diffs switch to "batched" mode where the global index contains only metadata
// and ChunkIndex, and each batch file carries only its own chunks.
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

	chunks := make([]LLMChunk, 0, len(m.Chunks))
	for _, c := range m.Chunks {
		chunks = append(chunks, buildLLMChunk(c, opts.MaxExcerptLines, opts.MaxExcerptChars, opts.MaxLineChars))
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
	batchMeta := make([]LLMBatch, 0, len(groups))
	index := LLMInput{
		SchemaVersion: SchemaVersion,
		Task:          "organize_code_review_tour",
		Repository: LLMRepository{
			Languages: langs,
		},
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
			Batches:           batchMeta,
		},
	}

	if len(groups) <= 1 {
		index.Mode = LLMModeSingle
		if len(chunks) > 0 {
			index.Chunks = chunks
		}
		if len(groups) == 1 {
			ids := make([]string, 0, len(groups[0].chunks))
			for _, ch := range groups[0].chunks {
				ids = append(ids, ch.ChunkID)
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
		ids := make([]string, 0, len(g.chunks))
		for _, ch := range g.chunks {
			ids = append(ids, ch.ChunkID)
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

	return LLMInputBundle{
		Index:   index,
		Batches: batchFiles,
	}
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
		c.DiffHunks,
		maxExcerptLines,
		maxExcerptChars,
		maxLineChars,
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

func compareLLMChunkFields(expected, actual LLMChunk, checkExcerpt bool) []string {
	var diffs []string
	if actual.ChunkID != expected.ChunkID {
		diffs = append(diffs, fmt.Sprintf("chunk_id: got %q, expected %q", actual.ChunkID, expected.ChunkID))
	}
	if actual.Path != expected.Path {
		diffs = append(diffs, fmt.Sprintf("path: got %q, expected %q", actual.Path, expected.Path))
	}
	if actual.OldPath != expected.OldPath {
		diffs = append(diffs, fmt.Sprintf("old_path: got %q, expected %q", actual.OldPath, expected.OldPath))
	}
	if actual.Language != expected.Language {
		diffs = append(diffs, fmt.Sprintf("language: got %q, expected %q", actual.Language, expected.Language))
	}
	if actual.Kind != expected.Kind {
		diffs = append(diffs, fmt.Sprintf("kind: got %q, expected %q", actual.Kind, expected.Kind))
	}
	if actual.Symbol != expected.Symbol {
		diffs = append(diffs, fmt.Sprintf("symbol: got %q, expected %q", actual.Symbol, expected.Symbol))
	}
	if actual.ChangeType != expected.ChangeType {
		diffs = append(diffs, fmt.Sprintf("change_type: got %q, expected %q", actual.ChangeType, expected.ChangeType))
	}
	if actual.MappingStatus != expected.MappingStatus {
		diffs = append(diffs, fmt.Sprintf("mapping_status: got %q, expected %q", actual.MappingStatus, expected.MappingStatus))
	}
	if actual.IsBinary != expected.IsBinary {
		diffs = append(diffs, fmt.Sprintf("is_binary: got %t, expected %t", actual.IsBinary, expected.IsBinary))
	}
	if actual.Truncated != expected.Truncated {
		diffs = append(diffs, fmt.Sprintf("truncated: got %t, expected %t", actual.Truncated, expected.Truncated))
	}
	if actual.TotalDiffLines != expected.TotalDiffLines {
		diffs = append(diffs, fmt.Sprintf("total_diff_lines: got %d, expected %d", actual.TotalDiffLines, expected.TotalDiffLines))
	}
	if actual.ExcerptChars != expected.ExcerptChars {
		diffs = append(diffs, fmt.Sprintf("excerpt_chars: got %d, expected %d", actual.ExcerptChars, expected.ExcerptChars))
	}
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
	if actual.AllowedChunkIDsOnly != expected.AllowedChunkIDsOnly {
		diffs = append(diffs, fmt.Sprintf("allowed_chunk_ids_only: got %t, expected %t", actual.AllowedChunkIDsOnly, expected.AllowedChunkIDsOnly))
	}
	if actual.RequireAllChunks != expected.RequireAllChunks {
		diffs = append(diffs, fmt.Sprintf("require_all_chunks: got %t, expected %t", actual.RequireAllChunks, expected.RequireAllChunks))
	}
	if actual.NoLineNumbers != expected.NoLineNumbers {
		diffs = append(diffs, fmt.Sprintf("no_line_numbers: got %t, expected %t", actual.NoLineNumbers, expected.NoLineNumbers))
	}
	if actual.NoDuplicateChunks != expected.NoDuplicateChunks {
		diffs = append(diffs, fmt.Sprintf("no_duplicate_chunks: got %t, expected %t", actual.NoDuplicateChunks, expected.NoDuplicateChunks))
	}
	if actual.InferredCrossBatchOnly != expected.InferredCrossBatchOnly {
		diffs = append(diffs, fmt.Sprintf("inferred_cross_batch_only: got %t, expected %t", actual.InferredCrossBatchOnly, expected.InferredCrossBatchOnly))
	}
	if actual.FailOnBatchError != expected.FailOnBatchError {
		diffs = append(diffs, fmt.Sprintf("fail_on_batch_error: got %t, expected %t", actual.FailOnBatchError, expected.FailOnBatchError))
	}
	return diffs
}

// ValidateLLMChunkAgainstManifest verifies that an LLMChunk exactly matches the deterministic
// projection of the authoritative manifest Chunk under the given batching excerpt limits.
func ValidateLLMChunkAgainstManifest(expected Chunk, actual LLMChunk, batching LLMBatching) []string {
	canonical := buildLLMChunk(expected, batching.MaxExcerptLines, batching.MaxExcerptChars, effectiveMaxLineChars(batching))
	return compareLLMChunkFields(canonical, actual, true)
}

func validateBatchFileWithChunkMap(chunkByID map[string]Chunk, llm LLMInput, expectedBatch LLMBatch, bf LLMBatchFile) []string {
	var errs []string
	fileLabel := ""
	if expectedBatch.File != "" {
		fileLabel = fmt.Sprintf(" input file %q", expectedBatch.File)
	}
	if bf.SchemaVersion != SchemaVersion {
		errs = append(errs, fmt.Sprintf("batch %d%s has schema_version %q, expected %q", expectedBatch.BatchIndex, fileLabel, bf.SchemaVersion, SchemaVersion))
	}
	if bf.Task != "analyze_review_batch" {
		errs = append(errs, fmt.Sprintf("batch %d%s has task %q, expected %q", expectedBatch.BatchIndex, fileLabel, bf.Task, "analyze_review_batch"))
	}
	if bf.BatchIndex != expectedBatch.BatchIndex {
		errs = append(errs, fmt.Sprintf("batch %d%s has batch_index %d, expected %d", expectedBatch.BatchIndex, fileLabel, bf.BatchIndex, expectedBatch.BatchIndex))
	}
	if bf.TotalBatches != llm.Batching.TotalBatches {
		errs = append(errs, fmt.Sprintf("batch %d%s has total_batches %d, expected %d", expectedBatch.BatchIndex, fileLabel, bf.TotalBatches, llm.Batching.TotalBatches))
	}
	if bf.SummaryFile != expectedBatch.SummaryFile {
		errs = append(errs, fmt.Sprintf("batch %d%s has summary_file %q, expected %q", expectedBatch.BatchIndex, fileLabel, bf.SummaryFile, expectedBatch.SummaryFile))
	}
	if bf.ChunkCount != expectedBatch.ChunkCount {
		errs = append(errs, fmt.Sprintf("batch %d%s has chunk_count %d, expected %d", expectedBatch.BatchIndex, fileLabel, bf.ChunkCount, expectedBatch.ChunkCount))
	}
	if bf.EstimatedChars != expectedBatch.EstimatedChars {
		errs = append(errs, fmt.Sprintf("batch %d%s has estimated_chars %d, expected %d", expectedBatch.BatchIndex, fileLabel, bf.EstimatedChars, expectedBatch.EstimatedChars))
	}
	if diffs := compareLLMConstraints(llm.Constraints, bf.Constraints); len(diffs) > 0 {
		errs = append(errs, fmt.Sprintf("batch %d%s constraints mismatch with llm-input: %s", expectedBatch.BatchIndex, fileLabel, strings.Join(diffs, "; ")))
	}
	if len(bf.ChunkIDs) != len(expectedBatch.ChunkIDs) {
		errs = append(errs, fmt.Sprintf("batch %d%s has %d chunk_ids, expected %d", expectedBatch.BatchIndex, fileLabel, len(bf.ChunkIDs), len(expectedBatch.ChunkIDs)))
	} else {
		for j := range expectedBatch.ChunkIDs {
			if bf.ChunkIDs[j] != expectedBatch.ChunkIDs[j] {
				errs = append(errs, fmt.Sprintf("batch %d%s chunk_ids[%d] is %q, expected %q", expectedBatch.BatchIndex, fileLabel, j, bf.ChunkIDs[j], expectedBatch.ChunkIDs[j]))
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
			mc, ok := chunkByID[id]
			if !ok {
				errs = append(errs, fmt.Sprintf("batch %d%s references unknown manifest chunk_id %q", expectedBatch.BatchIndex, fileLabel, id))
				continue
			}
			if diffs := ValidateLLMChunkAgainstManifest(mc, bf.Chunks[j], llm.Batching); len(diffs) > 0 {
				errs = append(errs, fmt.Sprintf("batch %d%s chunk %q content mismatch with manifest: %s", expectedBatch.BatchIndex, fileLabel, id, strings.Join(diffs, "; ")))
			}
		}
	}
	return errs
}

// ValidateBatchFileAgainstManifest verifies an LLMBatchFile's metadata, chunk order,
// and full chunk contents against the authoritative Manifest and LLMInput index.
func ValidateBatchFileAgainstManifest(m Manifest, llm LLMInput, expectedBatch LLMBatch, bf LLMBatchFile) []string {
	chunkByID := make(map[string]Chunk, len(m.Chunks))
	for _, c := range m.Chunks {
		chunkByID[c.ID] = c
	}
	return validateBatchFileWithChunkMap(chunkByID, llm, expectedBatch, bf)
}

// ValidateLLMInputAgainstManifest deterministically validates an LLMInput index against a Manifest.
func ValidateLLMInputAgainstManifest(m Manifest, llm LLMInput) error {
	if llm.SchemaVersion != SchemaVersion {
		return fmt.Errorf("invalid llm-input schema_version %q (expected %q)", llm.SchemaVersion, SchemaVersion)
	}
	if llm.Task != "organize_code_review_tour" {
		return fmt.Errorf("invalid llm-input task %q (expected %q)", llm.Task, "organize_code_review_tour")
	}
	if llm.Mode != LLMModeSingle && llm.Mode != LLMModeBatched {
		return fmt.Errorf("invalid llm-input mode %q", llm.Mode)
	}
	if llm.Stats.ChunksTotal != len(m.Chunks) {
		return fmt.Errorf("stats.chunks_total (%d) does not match manifest chunks length (%d)", llm.Stats.ChunksTotal, len(m.Chunks))
	}
	if !slices.Equal(llm.Repository.Languages, m.Repository.Languages) {
		return fmt.Errorf("repository.languages (%v) does not match manifest (%v)", llm.Repository.Languages, m.Repository.Languages)
	}
	if llm.Stats.FilesTotal != m.Stats.FilesTotal {
		return fmt.Errorf("stats.files_total (%d) does not match manifest (%d)", llm.Stats.FilesTotal, m.Stats.FilesTotal)
	}
	if llm.Stats.BinaryFiles != m.Stats.BinaryFiles {
		return fmt.Errorf("stats.binary_files (%d) does not match manifest (%d)", llm.Stats.BinaryFiles, m.Stats.BinaryFiles)
	}
	if llm.Stats.UnsupportedFiles != m.Stats.UnsupportedFiles {
		return fmt.Errorf("stats.unsupported_files (%d) does not match manifest (%d)", llm.Stats.UnsupportedFiles, m.Stats.UnsupportedFiles)
	}
	if llm.Batching.MaxChunksPerBatch < 1 {
		return fmt.Errorf("batching.max_chunks_per_batch must be >= 1, got %d", llm.Batching.MaxChunksPerBatch)
	}
	if llm.Batching.MaxCharsPerBatch < 1 {
		return fmt.Errorf("batching.max_chars_per_batch must be >= 1, got %d", llm.Batching.MaxCharsPerBatch)
	}
	if llm.Batching.MaxExcerptLines < 1 {
		return fmt.Errorf("batching.max_excerpt_lines must be >= 1, got %d", llm.Batching.MaxExcerptLines)
	}
	if llm.Batching.MaxExcerptChars < 1 {
		return fmt.Errorf("batching.max_excerpt_chars must be >= 1, got %d", llm.Batching.MaxExcerptChars)
	}
	if llm.Batching.MaxLineChars < 0 {
		return fmt.Errorf("batching.max_line_chars must be >= 0, got %d", llm.Batching.MaxLineChars)
	}
	if llm.Batching.TotalBatches != len(llm.Batching.Batches) {
		return fmt.Errorf("total_batches (%d) does not match batches length (%d)", llm.Batching.TotalBatches, len(llm.Batching.Batches))
	}

	chunkByID := make(map[string]Chunk, len(m.Chunks))
	for _, c := range m.Chunks {
		if _, dup := chunkByID[c.ID]; dup {
			return fmt.Errorf("manifest contains duplicate chunk_id %q", c.ID)
		}
		chunkByID[c.ID] = c
	}

	assigned := make(map[string]int, len(m.Chunks))
	for i, b := range llm.Batching.Batches {
		if b.BatchIndex != i+1 {
			return fmt.Errorf("batch at position %d has unexpected batch_index %d", i, b.BatchIndex)
		}
		if b.ChunkCount < 1 {
			return fmt.Errorf("batch %d chunk_count must be >= 1, got %d", b.BatchIndex, b.ChunkCount)
		}
		if b.ChunkCount != len(b.ChunkIDs) {
			return fmt.Errorf("batch %d chunk_count (%d) does not match chunk_ids length (%d)", b.BatchIndex, b.ChunkCount, len(b.ChunkIDs))
		}
		for _, id := range b.ChunkIDs {
			if _, ok := chunkByID[id]; !ok {
				return fmt.Errorf("batch %d references unknown chunk_id %q", b.BatchIndex, id)
			}
			if prev, dup := assigned[id]; dup {
				return fmt.Errorf("chunk_id %q assigned to multiple batches (%d and %d)", id, prev, b.BatchIndex)
			}
			assigned[id] = b.BatchIndex
		}
	}

	var missing []string
	for _, c := range m.Chunks {
		if _, ok := assigned[c.ID]; !ok {
			missing = append(missing, c.ID)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("manifest chunk_ids missing from batches: %v", missing)
	}

	if llm.Mode == LLMModeSingle {
		if len(llm.ChunkIndex) > 0 {
			return fmt.Errorf("single mode must not populate chunk_index")
		}
		if len(m.Chunks) == 0 {
			if llm.Batching.TotalBatches != 0 {
				return fmt.Errorf("single mode with 0 chunks must have total_batches 0, got %d", llm.Batching.TotalBatches)
			}
			if len(llm.Chunks) != 0 {
				return fmt.Errorf("single mode with 0 chunks must have 0 inline chunks, got %d", len(llm.Chunks))
			}
		} else if llm.Batching.TotalBatches != 1 {
			return fmt.Errorf("single mode with %d chunks must have total_batches 1, got %d", len(m.Chunks), llm.Batching.TotalBatches)
		}
		for _, b := range llm.Batching.Batches {
			if b.File != "" || b.SummaryFile != "" {
				return fmt.Errorf("single mode batch %d must not set file or summary_file", b.BatchIndex)
			}
		}
		if len(llm.Chunks) != len(m.Chunks) {
			return fmt.Errorf("single mode inline chunks length (%d) does not match manifest chunks (%d)", len(llm.Chunks), len(m.Chunks))
		}
		seenInline := make(map[string]struct{}, len(llm.Chunks))
		maxLineChars := effectiveMaxLineChars(llm.Batching)
		expectedChars := 0
		for i, ch := range llm.Chunks {
			mc, ok := chunkByID[ch.ChunkID]
			if !ok {
				return fmt.Errorf("single mode inline chunks references unknown chunk_id %q", ch.ChunkID)
			}
			if _, dup := seenInline[ch.ChunkID]; dup {
				return fmt.Errorf("single mode inline chunks contains duplicate chunk_id %q", ch.ChunkID)
			}
			seenInline[ch.ChunkID] = struct{}{}
			if len(m.Chunks) > 0 && ch.ChunkID != llm.Batching.Batches[0].ChunkIDs[i] {
				return fmt.Errorf("single mode inline chunk at position %d (%q) does not match batch chunk_ids (%q)", i, ch.ChunkID, llm.Batching.Batches[0].ChunkIDs[i])
			}
			canonical := buildLLMChunk(mc, llm.Batching.MaxExcerptLines, llm.Batching.MaxExcerptChars, maxLineChars)
			if diffs := compareLLMChunkFields(canonical, ch, true); len(diffs) > 0 {
				return fmt.Errorf("batch 1 chunk %q content mismatch with manifest: %s", ch.ChunkID, strings.Join(diffs, "; "))
			}
			expectedChars += estimateChunkChars(canonical)
		}
		var missingInline []string
		for _, c := range m.Chunks {
			if _, ok := seenInline[c.ID]; !ok {
				missingInline = append(missingInline, c.ID)
			}
		}
		if len(missingInline) > 0 {
			slices.Sort(missingInline)
			return fmt.Errorf("manifest chunk_ids missing from single mode inline chunks: %v", missingInline)
		}
		if len(m.Chunks) > 0 && llm.Batching.Batches[0].EstimatedChars != expectedChars {
			return fmt.Errorf("batch 1 estimated_chars (%d) does not match manifest projection (%d)", llm.Batching.Batches[0].EstimatedChars, expectedChars)
		}
		return nil
	}

	// Batched mode validation.
	if len(llm.Chunks) > 0 {
		return fmt.Errorf("batched mode global index must not contain full chunks")
	}
	if llm.Batching.TotalBatches < 1 {
		return fmt.Errorf("batched mode must have at least 1 batch, got %d", llm.Batching.TotalBatches)
	}

	seenPaths := make(map[string]struct{}, len(llm.Batching.Batches)*2)
	for _, b := range llm.Batching.Batches {
		filePath, err := ValidateArtifactRelPath(b.File)
		if err != nil {
			return fmt.Errorf("batch %d invalid file path: %w", b.BatchIndex, err)
		}
		summaryPath, err := ValidateArtifactRelPath(b.SummaryFile)
		if err != nil {
			return fmt.Errorf("batch %d invalid summary_file path: %w", b.BatchIndex, err)
		}
		if filePath == summaryPath {
			return fmt.Errorf("batch %d file and summary_file must differ (%q)", b.BatchIndex, filePath)
		}
		if _, dup := seenPaths[filePath]; dup {
			return fmt.Errorf("duplicate artifact path %q across batches", filePath)
		}
		seenPaths[filePath] = struct{}{}
		if _, dup := seenPaths[summaryPath]; dup {
			return fmt.Errorf("duplicate artifact path %q across batches", summaryPath)
		}
		seenPaths[summaryPath] = struct{}{}
	}

	if len(llm.ChunkIndex) != len(m.Chunks) {
		return fmt.Errorf("batched mode chunk_index length (%d) does not match manifest chunks (%d)", len(llm.ChunkIndex), len(m.Chunks))
	}
	seenIndex := make(map[string]struct{}, len(llm.ChunkIndex))
	maxLineChars := effectiveMaxLineChars(llm.Batching)
	expectedBatchChars := make(map[int]int, len(llm.Batching.Batches))
	for _, e := range llm.ChunkIndex {
		mc, ok := chunkByID[e.ChunkID]
		if !ok {
			return fmt.Errorf("chunk_index references unknown chunk_id %q", e.ChunkID)
		}
		if _, dup := seenIndex[e.ChunkID]; dup {
			return fmt.Errorf("chunk_index contains duplicate chunk_id %q", e.ChunkID)
		}
		seenIndex[e.ChunkID] = struct{}{}
		if e.BatchIndex < 1 || e.BatchIndex > llm.Batching.TotalBatches || assigned[e.ChunkID] != e.BatchIndex {
			return fmt.Errorf("chunk_index batch_index for %q (%d) disagrees with batch allocation (%d)", e.ChunkID, e.BatchIndex, assigned[e.ChunkID])
		}
		canonical := buildLLMChunk(mc, llm.Batching.MaxExcerptLines, llm.Batching.MaxExcerptChars, maxLineChars)
		if diffs := compareLLMChunkFields(canonical, chunkIndexEntryAsLLMChunk(e), false); len(diffs) > 0 {
			return fmt.Errorf("batch %d chunk_index %q content mismatch with manifest: %s", e.BatchIndex, e.ChunkID, strings.Join(diffs, "; "))
		}
		expectedBatchChars[e.BatchIndex] += estimateChunkChars(canonical)
	}
	var missingIndex []string
	for _, c := range m.Chunks {
		if _, ok := seenIndex[c.ID]; !ok {
			missingIndex = append(missingIndex, c.ID)
		}
	}
	if len(missingIndex) > 0 {
		slices.Sort(missingIndex)
		return fmt.Errorf("manifest chunk_ids missing from chunk_index: %v", missingIndex)
	}
	for _, b := range llm.Batching.Batches {
		if b.EstimatedChars != expectedBatchChars[b.BatchIndex] {
			return fmt.Errorf("batch %d estimated_chars (%d) does not match manifest projection (%d)", b.BatchIndex, b.EstimatedChars, expectedBatchChars[b.BatchIndex])
		}
	}
	return nil
}

// ValidateBatchAllocation verifies that every manifest chunk is assigned to exactly one batch,
// no duplicates or unknown IDs exist, and batched mode never embeds full excerpts in the global index.
func ValidateBatchAllocation(m Manifest, bundle LLMInputBundle) error {
	if err := ValidateLLMInputAgainstManifest(m, bundle.Index); err != nil {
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

	chunkByID := make(map[string]Chunk, len(m.Chunks))
	for _, c := range m.Chunks {
		chunkByID[c.ID] = c
	}

	for i, bf := range bundle.Batches {
		if errs := validateBatchFileWithChunkMap(chunkByID, idx, idx.Batching.Batches[i], bf); len(errs) > 0 {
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
	all := make([]LLMDiffLine, 0)
	anyLineTruncated := false
	for i, h := range hunks {
		if i > 0 {
			all = append(all, LLMDiffLine{Type: "context", Code: "..."})
		}
		for _, l := range h.Lines {
			code, lineCut := truncateLine(l.Code, maxLineChars)
			if lineCut {
				anyLineTruncated = true
			}
			all = append(all, LLMDiffLine{
				Type: l.Type,
				Code: code,
			})
			totalLines++
		}
	}

	allRunes := countRunes(all)
	if len(all) <= maxLines && allRunes <= maxChars {
		return all, totalLines, allRunes, anyLineTruncated
	}

	// Keep head and tail lines within both line and rune budgets.
	truncated = true
	headLimit := max(maxLines*2/3, 1)
	tailLimit := max(maxLines-headLimit-1, 0)
	if headLimit >= len(all) {
		headLimit = len(all)
		tailLimit = 0
	}

	headBudget := max(maxChars*2/3, 1)

	out := make([]LLMDiffLine, 0, maxLines)
	usedChars := 0
	for i := 0; i < headLimit && i < len(all); i++ {
		code := all[i].Code
		rc := utf8.RuneCountInString(code)
		if i == 0 && rc > headBudget {
			code, _ = truncateLine(code, headBudget)
			rc = utf8.RuneCountInString(code)
		} else if usedChars+rc > headBudget && i > 0 {
			break
		}
		out = append(out, LLMDiffLine{Type: all[i].Type, Code: code})
		usedChars += rc
	}
	headKept := len(out)

	// Walk backward to collect tail lines that fit within remaining line and rune budgets.
	var tailRev []LLMDiffLine
	markerReserve := utf8.RuneCountInString("... [excerpt truncated: 99999 diff lines omitted] ...")
	remChars := maxChars - usedChars
	if tailLimit > 0 && remChars > markerReserve {
		tailBudget := remChars - markerReserve
		tailUsed := 0
		for i := len(all) - 1; i >= headKept && len(tailRev) < tailLimit; i-- {
			rc := utf8.RuneCountInString(all[i].Code)
			if tailUsed+rc > tailBudget {
				if len(tailRev) == 0 {
					continue
				}
				break
			}
			tailRev = append(tailRev, all[i])
			tailUsed += rc
		}
	}

	tailStart := len(all) - len(tailRev)
	omitted := tailStart - headKept
	if omitted > 0 {
		out = append(out, LLMDiffLine{
			Type: "context",
			Code: fmt.Sprintf("... [excerpt truncated: %d diff lines omitted] ...", omitted),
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
// without claiming characters equal tokens. Uses UTF-8 byte lengths so multi-byte text
// (e.g. CJK comments/strings) naturally weighs more than ASCII.
func estimateChunkChars(c LLMChunk) int {
	n := 120 + len(c.ChunkID) + len(c.Path) + len(c.OldPath) + len(c.Language) + len(c.Kind) + len(c.Symbol) + len(c.ChangeType)
	for _, l := range c.DiffExcerpt {
		n += len(l.Code) + 25
	}
	return n
}
