package manifest

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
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
		excerpt, totalLines, excerptChars, truncated := buildExcerpt(
			c.DiffHunks,
			opts.MaxExcerptLines,
			opts.MaxExcerptChars,
			opts.MaxLineChars,
		)
		chunks = append(chunks, LLMChunk{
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
		})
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
	if len(rel) >= 2 && isASCIIAlpha(rel[0]) && rel[1] == ':' {
		return "", fmt.Errorf("artifact path %q must not include a Windows drive prefix", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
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
	if llm.Batching.TotalBatches != len(llm.Batching.Batches) {
		return fmt.Errorf("total_batches (%d) does not match batches length (%d)", llm.Batching.TotalBatches, len(llm.Batching.Batches))
	}

	valid := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		if _, dup := valid[c.ID]; dup {
			return fmt.Errorf("manifest contains duplicate chunk_id %q", c.ID)
		}
		valid[c.ID] = struct{}{}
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
			if _, ok := valid[id]; !ok {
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
		sort.Strings(missing)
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
		for i, ch := range llm.Chunks {
			if _, ok := valid[ch.ChunkID]; !ok {
				return fmt.Errorf("single mode inline chunks references unknown chunk_id %q", ch.ChunkID)
			}
			if _, dup := seenInline[ch.ChunkID]; dup {
				return fmt.Errorf("single mode inline chunks contains duplicate chunk_id %q", ch.ChunkID)
			}
			seenInline[ch.ChunkID] = struct{}{}
			if len(m.Chunks) > 0 && ch.ChunkID != llm.Batching.Batches[0].ChunkIDs[i] {
				return fmt.Errorf("single mode inline chunk at position %d (%q) does not match batch chunk_ids (%q)", i, ch.ChunkID, llm.Batching.Batches[0].ChunkIDs[i])
			}
		}
		var missingInline []string
		for _, c := range m.Chunks {
			if _, ok := seenInline[c.ID]; !ok {
				missingInline = append(missingInline, c.ID)
			}
		}
		if len(missingInline) > 0 {
			sort.Strings(missingInline)
			return fmt.Errorf("manifest chunk_ids missing from single mode inline chunks: %v", missingInline)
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
	for _, e := range llm.ChunkIndex {
		if _, ok := valid[e.ChunkID]; !ok {
			return fmt.Errorf("chunk_index references unknown chunk_id %q", e.ChunkID)
		}
		if _, dup := seenIndex[e.ChunkID]; dup {
			return fmt.Errorf("chunk_index contains duplicate chunk_id %q", e.ChunkID)
		}
		seenIndex[e.ChunkID] = struct{}{}
		if e.BatchIndex < 1 || e.BatchIndex > llm.Batching.TotalBatches || assigned[e.ChunkID] != e.BatchIndex {
			return fmt.Errorf("chunk_index batch_index for %q (%d) disagrees with batch allocation (%d)", e.ChunkID, e.BatchIndex, assigned[e.ChunkID])
		}
	}
	var missingIndex []string
	for _, c := range m.Chunks {
		if _, ok := seenIndex[c.ID]; !ok {
			missingIndex = append(missingIndex, c.ID)
		}
	}
	if len(missingIndex) > 0 {
		sort.Strings(missingIndex)
		return fmt.Errorf("manifest chunk_ids missing from chunk_index: %v", missingIndex)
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

	for i, bf := range bundle.Batches {
		meta := idx.Batching.Batches[i]
		if bf.BatchIndex != meta.BatchIndex || bf.TotalBatches != idx.Batching.TotalBatches {
			return fmt.Errorf("batch file %d has mismatched batch numbering (%d/%d)", i+1, bf.BatchIndex, bf.TotalBatches)
		}
		if bf.SummaryFile != meta.SummaryFile {
			return fmt.Errorf("batch file %d summary_file (%q) disagrees with index metadata (%q)", bf.BatchIndex, bf.SummaryFile, meta.SummaryFile)
		}
		if bf.ChunkCount != len(meta.ChunkIDs) || len(bf.Chunks) != len(meta.ChunkIDs) || len(bf.ChunkIDs) != len(meta.ChunkIDs) {
			return fmt.Errorf("batch file %d chunk count does not match index metadata", bf.BatchIndex)
		}
		for j, id := range meta.ChunkIDs {
			if bf.ChunkIDs[j] != id || bf.Chunks[j].ChunkID != id {
				return fmt.Errorf("batch file %d chunk at position %d disagrees with index (%q)", bf.BatchIndex, j, id)
			}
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
	headLimit := maxLines * 2 / 3
	if headLimit < 1 {
		headLimit = 1
	}
	tailLimit := maxLines - headLimit - 1
	if tailLimit < 0 {
		tailLimit = 0
	}
	if headLimit >= len(all) {
		headLimit = len(all)
		tailLimit = 0
	}

	headBudget := maxChars * 2 / 3
	if headBudget < 1 {
		headBudget = 1
	}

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
	for i := len(tailRev) - 1; i >= 0; i-- {
		out = append(out, tailRev[i])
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
