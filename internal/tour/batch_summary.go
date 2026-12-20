package tour

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

// ValidateBatchSummary strictly validates a single Stage 1 batch summary JSON payload
// against batch-summary.schema.json, the expected batch assignment, and manifest chunk IDs.
func ValidateBatchSummary(m manifest.Manifest, expectedBatch manifest.LLMBatch, totalBatches int, summaryJSON []byte) (*BatchSummary, []string, error) {
	allValid := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		allValid[c.ID] = struct{}{}
	}
	return validateBatchSummaryWithSet(allValid, expectedBatch, totalBatches, summaryJSON)
}

func validateBatchSummaryWithSet(allValid map[string]struct{}, expectedBatch manifest.LLMBatch, totalBatches int, summaryJSON []byte) (*BatchSummary, []string, error) {
	var s BatchSummary
	if err := schema.DecodeStrictJSON(summaryJSON, &s); err != nil {
		return nil, []string{fmt.Sprintf("batch %d summary JSON syntax/field error: %v", expectedBatch.BatchIndex, err)}, errors.New("batch summary validation failed")
	}

	var errs []string
	if err := schema.ValidateBatchSummary(summaryJSON); err != nil {
		errs = append(errs, fmt.Sprintf("batch %d summary schema validation failed: %v", expectedBatch.BatchIndex, err))
	}

	if s.BatchIndex != expectedBatch.BatchIndex {
		errs = append(errs, fmt.Sprintf("batch summary has batch_index %d, expected %d", s.BatchIndex, expectedBatch.BatchIndex))
	}
	if s.TotalBatches != totalBatches {
		errs = append(errs, fmt.Sprintf("batch %d summary has total_batches %d, expected %d", expectedBatch.BatchIndex, s.TotalBatches, totalBatches))
	}

	if s.Status != BatchStatusCompleted {
		detail := strings.TrimSpace(s.Error)
		if detail == "" {
			detail = "no error detail provided"
		}
		errs = append(errs, fmt.Sprintf("batch %d failed analysis: %s", expectedBatch.BatchIndex, detail))
		return nil, errs, fmt.Errorf("batch %d failed analysis", expectedBatch.BatchIndex)
	}

	expectedSet := make(map[string]struct{}, len(expectedBatch.ChunkIDs))
	for _, id := range expectedBatch.ChunkIDs {
		expectedSet[id] = struct{}{}
	}

	seen := make(map[string]struct{}, len(s.Chunks))
	for _, ch := range s.Chunks {
		if _, ok := allValid[ch.ChunkID]; !ok {
			errs = append(errs, fmt.Sprintf("batch %d summary references unknown chunk_id %q", expectedBatch.BatchIndex, ch.ChunkID))
			continue
		}
		if _, ok := expectedSet[ch.ChunkID]; !ok {
			errs = append(errs, fmt.Sprintf("batch %d summary includes chunk_id %q not assigned to this batch", expectedBatch.BatchIndex, ch.ChunkID))
			continue
		}
		if _, dup := seen[ch.ChunkID]; dup {
			errs = append(errs, fmt.Sprintf("batch %d summary contains duplicate chunk_id %q", expectedBatch.BatchIndex, ch.ChunkID))
			continue
		}
		seen[ch.ChunkID] = struct{}{}

		for j, link := range ch.RelatedChunksInferred {
			if link.TargetChunkID != "" {
				if _, ok := allValid[link.TargetChunkID]; !ok {
					errs = append(errs, fmt.Sprintf("batch %d chunk %q related_chunks_inferred[%d] references unknown target_chunk_id %q", expectedBatch.BatchIndex, ch.ChunkID, j, link.TargetChunkID))
				}
			}
		}
	}

	var missing []string
	for _, id := range expectedBatch.ChunkIDs {
		if _, ok := seen[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		errs = append(errs, fmt.Sprintf("batch %d summary missing chunk_ids: %v", expectedBatch.BatchIndex, missing))
	}

	if len(errs) > 0 {
		return nil, errs, fmt.Errorf("batch %d summary validation failed with %d error(s)", expectedBatch.BatchIndex, len(errs))
	}
	return &s, nil, nil
}

func validateBatchInputUnderRoot(proj *manifest.ManifestProjection, llm manifest.LLMInput, root *os.Root, b manifest.LLMBatch) []string {
	data, err := readFileUnderRoot(root, b.File)
	if err != nil {
		return []string{fmt.Sprintf("batch %d missing or unreadable input file %q: %v", b.BatchIndex, b.File, err)}
	}
	var bf manifest.LLMBatchFile
	if err := schema.DecodeStrictJSON(data, &bf); err != nil {
		return []string{fmt.Sprintf("batch %d input file %q JSON syntax/field error: %v", b.BatchIndex, b.File, err)}
	}
	var errs []string
	if err := schema.ValidateLLMBatch(data); err != nil {
		errs = append(errs, fmt.Sprintf("batch %d input file %q schema validation failed: %v", b.BatchIndex, b.File, err))
	}
	errs = append(errs, proj.ValidateBatchFile(llm, b, bf)...)
	return errs
}

func validateBatchSummaryUnderRoot(allValid map[string]struct{}, llm manifest.LLMInput, root *os.Root, b manifest.LLMBatch) (*BatchSummary, []string) {
	data, err := readFileUnderRoot(root, b.SummaryFile)
	if err != nil {
		return nil, []string{fmt.Sprintf("batch %d missing or unreadable summary file %s: %v", b.BatchIndex, b.SummaryFile, err)}
	}
	s, sErrs, err := validateBatchSummaryWithSet(allValid, b, llm.Batching.TotalBatches, data)
	if err != nil {
		return nil, sErrs
	}
	return s, nil
}

type batchCheckMode uint8

const (
	checkInputsOnly batchCheckMode = iota
	checkSummariesOnly
	checkBothArtifacts
)

func validateBatched(m manifest.Manifest, llm manifest.LLMInput, proj *manifest.ManifestProjection, baseDir string, mode batchCheckMode, label string) ([]BatchSummary, []string, error) {
	if llm.Mode != manifest.LLMModeBatched {
		return nil, nil, nil
	}
	if proj == nil {
		var err error
		proj, err = manifest.ValidateLLMInputWithProjection(m, llm)
		if err != nil {
			return nil, []string{err.Error()}, fmt.Errorf("%s failed: %w", label, err)
		}
	}

	root, err := os.OpenRoot(baseDir)
	if err != nil {
		msg := fmt.Sprintf("cannot open artifact root %q: %v", baseDir, err)
		return nil, []string{msg}, fmt.Errorf("%s failed: %w", label, err)
	}
	defer root.Close()

	allValid := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		allValid[c.ID] = struct{}{}
	}

	n := len(llm.Batching.Batches)
	type batchOutcome struct {
		summary *BatchSummary
		errs    []string
	}
	outcomes := make([]batchOutcome, n)

	checkOne := func(i int) {
		b := llm.Batching.Batches[i]
		var bErrs []string
		switch mode {
		case checkInputsOnly:
			bErrs = validateBatchInputUnderRoot(proj, llm, root, b)
		case checkSummariesOnly:
			if f, err := openRegularFileUnderRoot(root, b.File); err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					bErrs = append(bErrs, fmt.Sprintf("batch %d invalid or escaping batch file %q: %v", b.BatchIndex, b.File, err))
				}
			} else {
				_ = f.Close()
			}
			s, sErrs := validateBatchSummaryUnderRoot(allValid, llm, root, b)
			bErrs = append(bErrs, sErrs...)
			outcomes[i] = batchOutcome{summary: s, errs: bErrs}
			return
		case checkBothArtifacts:
			bErrs = append(bErrs, validateBatchInputUnderRoot(proj, llm, root, b)...)
			s, sErrs := validateBatchSummaryUnderRoot(allValid, llm, root, b)
			bErrs = append(bErrs, sErrs...)
			outcomes[i] = batchOutcome{summary: s, errs: bErrs}
			return
		}
		outcomes[i] = batchOutcome{errs: bErrs}
	}

	workers := min(runtime.GOMAXPROCS(0), n)
	if workers <= 1 || n < 4 {
		for i := range n {
			checkOne(i)
		}
	} else {
		jobs := make(chan int, n)
		for i := range n {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					checkOne(i)
				}
			}()
		}
		wg.Wait()
	}

	var errs []string
	var summaries []BatchSummary
	if mode != checkInputsOnly {
		summaries = make([]BatchSummary, 0, n)
	}
	for _, o := range outcomes {
		errs = append(errs, o.errs...)
		if mode != checkInputsOnly && o.summary != nil && len(o.errs) == 0 {
			summaries = append(summaries, *o.summary)
		}
	}
	if len(errs) > 0 {
		return nil, errs, fmt.Errorf("%s failed with %d error(s)", label, len(errs))
	}
	return summaries, nil, nil
}

// ValidateBatchInputFiles validates every on-disk Stage 1 batch input file referenced by a batched LLMInput.
func ValidateBatchInputFiles(m manifest.Manifest, llm manifest.LLMInput, baseDir string) ([]string, error) {
	_, errs, err := validateBatched(m, llm, nil, baseDir, checkInputsOnly, "batch input validation")
	return errs, err
}

// ValidateAllBatchSummaries validates every Stage 1 batch summary referenced by a batched LLMInput.
func ValidateAllBatchSummaries(m manifest.Manifest, llm manifest.LLMInput, baseDir string) ([]BatchSummary, []string, error) {
	return validateBatched(m, llm, nil, baseDir, checkSummariesOnly, "batch summary validation")
}

// ValidateSingleBatchArtifacts validates one Stage 1 batch input file and summary
// referenced by a batched LLMInput under baseDir using os.OpenRoot.
func ValidateSingleBatchArtifacts(m manifest.Manifest, llm manifest.LLMInput, baseDir string, b manifest.LLMBatch) ([]string, error) {
	proj, err := manifest.NewManifestProjection(m, llm.Batching)
	if err != nil {
		return []string{err.Error()}, err
	}
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		msg := fmt.Sprintf("cannot open artifact root %q: %v", baseDir, err)
		return []string{msg}, err
	}
	defer root.Close()

	allValid := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		allValid[c.ID] = struct{}{}
	}
	errs := validateBatchInputUnderRoot(proj, llm, root, b)
	_, sErrs := validateBatchSummaryUnderRoot(allValid, llm, root, b)
	errs = append(errs, sErrs...)
	if len(errs) > 0 {
		return errs, fmt.Errorf("batch %d artifact validation failed with %d error(s)", b.BatchIndex, len(errs))
	}
	return nil, nil
}

// ValidateBatchedArtifacts validates every Stage 1 batch input file and batch summary
// referenced by a batched LLMInput, reading each artifact file exactly once.
func ValidateBatchedArtifacts(m manifest.Manifest, llm manifest.LLMInput, baseDir string) ([]BatchSummary, []string, error) {
	return validateBatched(m, llm, nil, baseDir, checkBothArtifacts, "batch artifact validation")
}

// ValidateBatchedArtifactsWithProjection is like ValidateBatchedArtifacts but reuses an
// already-validated ManifestProjection to avoid recomputing canonical excerpts.
func ValidateBatchedArtifactsWithProjection(m manifest.Manifest, llm manifest.LLMInput, proj *manifest.ManifestProjection, baseDir string) ([]BatchSummary, []string, error) {
	return validateBatched(m, llm, proj, baseDir, checkBothArtifacts, "batch artifact validation")
}

func openRegularFileUnderRoot(root *os.Root, rel string) (*os.File, error) {
	cleaned, err := manifest.ValidateArtifactRelPath(rel)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(filepath.FromSlash(cleaned))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("path %q is not a regular file", cleaned)
	}
	return f, nil
}

func readFileUnderRoot(root *os.Root, rel string) ([]byte, error) {
	f, err := openRegularFileUnderRoot(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func readFileUnderDir(baseDir, rel string) ([]byte, error) {
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readFileUnderRoot(root, rel)
}
