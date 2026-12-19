package manifest

import "fmt"

const (
	DefaultMaxExcerptLines = 80
	DefaultMaxExcerptChars = 4000
	DefaultBatchSize       = 25
)

// LLMInputOptions controls excerpt truncation and batch planning.
type LLMInputOptions struct {
	MaxExcerptLines int
	MaxExcerptChars int
	BatchSize       int
}

// BuildLLMInput converts a Manifest into a line-number-free LLMInput with explicit batching.
func BuildLLMInput(m Manifest, opts LLMInputOptions) LLMInput {
	if opts.MaxExcerptLines <= 0 {
		opts.MaxExcerptLines = DefaultMaxExcerptLines
	}
	if opts.MaxExcerptChars <= 0 {
		opts.MaxExcerptChars = DefaultMaxExcerptChars
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}

	langs := m.Repository.Languages
	if langs == nil {
		langs = []string{}
	}

	chunks := make([]LLMChunk, 0, len(m.Chunks))
	for _, c := range m.Chunks {
		excerpt, totalLines, truncated := buildExcerpt(c.DiffHunks, opts.MaxExcerptLines, opts.MaxExcerptChars)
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
			DiffExcerpt:    excerpt,
		})
	}

	batches := make([]LLMBatch, 0)
	for i := 0; i < len(chunks); i += opts.BatchSize {
		end := i + opts.BatchSize
		if end > len(chunks) {
			end = len(chunks)
		}
		ids := make([]string, 0, end-i)
		for _, ch := range chunks[i:end] {
			ids = append(ids, ch.ChunkID)
		}
		batches = append(batches, LLMBatch{
			BatchIndex: len(batches) + 1,
			ChunkIDs:   ids,
		})
	}

	return LLMInput{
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
		Batching: LLMBatching{
			TotalBatches: len(batches),
			BatchSize:    opts.BatchSize,
			Batches:      batches,
		},
		Chunks: chunks,
	}
}

func buildExcerpt(hunks []DiffHunk, maxLines, maxChars int) (excerpt []LLMDiffLine, totalLines int, truncated bool) {
	all := make([]LLMDiffLine, 0)
	for i, h := range hunks {
		if i > 0 {
			all = append(all, LLMDiffLine{Type: "context", Code: "..."})
		}
		for _, l := range h.Lines {
			all = append(all, LLMDiffLine{
				Type: l.Type,
				Code: l.Code,
			})
			totalLines++
		}
	}

	if totalLines <= maxLines && countChars(all) <= maxChars {
		return all, totalLines, false
	}

	// Keep head and tail lines within both line and char budgets.
	truncated = true
	headCount := maxLines * 2 / 3
	tailCount := maxLines - headCount - 1
	if tailCount < 1 {
		tailCount = 1
	}
	if headCount >= len(all) {
		headCount = len(all) - 1
		tailCount = 0
	}

	out := make([]LLMDiffLine, 0, maxLines)
	chars := 0
	for i := 0; i < headCount && i < len(all); i++ {
		if chars+len(all[i].Code) > maxChars*2/3 && i > 0 {
			break
		}
		out = append(out, all[i])
		chars += len(all[i].Code)
	}
	headKept := len(out)
	tailStart := len(all) - tailCount
	if tailStart < headKept {
		tailStart = headKept
	}
	omitted := tailStart - headKept
	if omitted > 0 {
		out = append(out, LLMDiffLine{
			Type: "context",
			Code: fmt.Sprintf("... [excerpt truncated: %d diff lines omitted] ...", omitted),
		})
	}
	for i := tailStart; i < len(all); i++ {
		if chars+len(all[i].Code) > maxChars && i > tailStart {
			break
		}
		out = append(out, all[i])
		chars += len(all[i].Code)
	}
	return out, totalLines, truncated
}

func countChars(lines []LLMDiffLine) int {
	n := 0
	for _, l := range lines {
		n += len(l.Code)
	}
	return n
}
