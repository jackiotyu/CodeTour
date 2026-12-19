package tour

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

// ValidateBatchSummary strictly validates a single Stage 1 batch summary JSON payload
// against batch-summary.schema.json, the expected batch assignment, and manifest chunk IDs.
func ValidateBatchSummary(m manifest.Manifest, expectedBatch manifest.LLMBatch, totalBatches int, summaryJSON []byte) (*BatchSummary, []string, error) {
	dec := json.NewDecoder(bytes.NewReader(summaryJSON))
	dec.DisallowUnknownFields()
	var s BatchSummary
	if err := dec.Decode(&s); err != nil {
		return nil, []string{fmt.Sprintf("batch %d summary JSON syntax/field error: %v", expectedBatch.BatchIndex, err)}, errors.New("batch summary validation failed")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, []string{fmt.Sprintf("batch %d summary has unexpected trailing content after JSON object", expectedBatch.BatchIndex)}, errors.New("batch summary validation failed")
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

	allValid := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		allValid[c.ID] = struct{}{}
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
			if link.Basis != InferredBasis {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q related_chunks_inferred[%d] must have basis %q", expectedBatch.BatchIndex, ch.ChunkID, j, InferredBasis))
			}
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
		sort.Strings(missing)
		errs = append(errs, fmt.Sprintf("batch %d summary missing chunk_ids: %v", expectedBatch.BatchIndex, missing))
	}

	if len(errs) > 0 {
		return nil, errs, fmt.Errorf("batch %d summary validation failed with %d error(s)", expectedBatch.BatchIndex, len(errs))
	}
	return &s, nil, nil
}

// ValidateAllBatchSummaries validates every Stage 1 batch summary referenced by a batched LLMInput.
// For single-mode inputs it returns (nil, nil, nil).
func ValidateAllBatchSummaries(m manifest.Manifest, llm manifest.LLMInput, baseDir string) ([]BatchSummary, []string, error) {
	if llm.Mode != manifest.LLMModeBatched {
		return nil, nil, nil
	}

	var errs []string
	if llm.Batching.TotalBatches != len(llm.Batching.Batches) || len(llm.Batching.Batches) == 0 {
		errs = append(errs, fmt.Sprintf("invalid batched llm-input: total_batches=%d, batches=%d", llm.Batching.TotalBatches, len(llm.Batching.Batches)))
		return nil, errs, errors.New("batch summary validation failed")
	}

	valid := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		valid[c.ID] = struct{}{}
	}
	assigned := make(map[string]int, len(m.Chunks))
	for _, b := range llm.Batching.Batches {
		for _, id := range b.ChunkIDs {
			if _, ok := valid[id]; !ok {
				errs = append(errs, fmt.Sprintf("batch %d references unknown chunk_id %q", b.BatchIndex, id))
				continue
			}
			if prev, dup := assigned[id]; dup {
				errs = append(errs, fmt.Sprintf("chunk_id %q assigned to multiple batches (%d and %d)", id, prev, b.BatchIndex))
				continue
			}
			assigned[id] = b.BatchIndex
		}
	}
	var missingFromBatches []string
	for _, c := range m.Chunks {
		if _, ok := assigned[c.ID]; !ok {
			missingFromBatches = append(missingFromBatches, c.ID)
		}
	}
	if len(missingFromBatches) > 0 {
		sort.Strings(missingFromBatches)
		errs = append(errs, fmt.Sprintf("manifest chunk_ids missing from llm-input batches: %v", missingFromBatches))
	}

	summaries := make([]BatchSummary, 0, len(llm.Batching.Batches))
	for _, b := range llm.Batching.Batches {
		summaryPath, err := safeJoinUnder(baseDir, b.SummaryFile)
		if err != nil {
			errs = append(errs, fmt.Sprintf("batch %d invalid summary_file %q: %v", b.BatchIndex, b.SummaryFile, err))
			continue
		}
		data, err := os.ReadFile(summaryPath)
		if err != nil {
			errs = append(errs, fmt.Sprintf("batch %d missing or unreadable summary file %s: %v", b.BatchIndex, b.SummaryFile, err))
			continue
		}
		s, sErrs, err := ValidateBatchSummary(m, b, llm.Batching.TotalBatches, data)
		if err != nil {
			errs = append(errs, sErrs...)
			continue
		}
		summaries = append(summaries, *s)
	}

	if len(errs) > 0 {
		return nil, errs, fmt.Errorf("batch summary validation failed with %d error(s)", len(errs))
	}
	return summaries, nil, nil
}

func safeJoinUnder(baseDir, rel string) (string, error) {
	if rel == "" {
		return "", errors.New("empty path")
	}
	if filepath.IsAbs(rel) {
		return "", errors.New("absolute path not allowed")
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes base directory")
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(filepath.Join(absBase, cleaned))
	if err != nil {
		return "", err
	}
	if absTarget != absBase && !strings.HasPrefix(absTarget, absBase+string(filepath.Separator)) {
		return "", errors.New("resolved path escapes base directory")
	}
	return absTarget, nil
}
