package tour

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

// Size limits enforced on Stage 1 batch summaries, matching schemas/batch-summary.schema.json.
const (
	MaxBatchSummaryErrorChars   = 500
	MaxBatchNotesChars          = 1000
	MaxChunkChangeIntentChars   = 300
	MaxChunkBehaviorChangeChars = 400
	MaxChunkPotentialRisks      = 5
	MaxRiskSummaryChars         = 300
	MaxRiskSuggestedCheckChars  = 300
	MaxChunkReviewFocusItems    = 5
	MaxReviewFocusItemChars     = 200
	MaxChunkRelatedLinks        = 8
	MaxRelatedTargetHintChars   = 200
	MaxRelatedRelationChars     = 240
	MaxChunkUncertainties       = 5
	MaxUncertaintyItemChars     = 200
)

func validateBatchSummaryLimits(batchIndex int, s BatchSummary) []string {
	var errs []string
	if n := utf8.RuneCountInString(s.Error); n > MaxBatchSummaryErrorChars {
		errs = append(errs, fmt.Sprintf("batch %d summary error exceeds %d characters (got %d)", batchIndex, MaxBatchSummaryErrorChars, n))
	}
	if n := utf8.RuneCountInString(s.BatchNotes); n > MaxBatchNotesChars {
		errs = append(errs, fmt.Sprintf("batch %d summary batch_notes exceeds %d characters (got %d)", batchIndex, MaxBatchNotesChars, n))
	}
	for _, ch := range s.Chunks {
		if n := utf8.RuneCountInString(ch.ChangeIntent); n > MaxChunkChangeIntentChars {
			errs = append(errs, fmt.Sprintf("batch %d chunk %q change_intent exceeds %d characters (got %d)", batchIndex, ch.ChunkID, MaxChunkChangeIntentChars, n))
		}
		if n := utf8.RuneCountInString(ch.BehaviorChange); n > MaxChunkBehaviorChangeChars {
			errs = append(errs, fmt.Sprintf("batch %d chunk %q behavior_change exceeds %d characters (got %d)", batchIndex, ch.ChunkID, MaxChunkBehaviorChangeChars, n))
		}
		if n := len(ch.PotentialRisks); n > MaxChunkPotentialRisks {
			errs = append(errs, fmt.Sprintf("batch %d chunk %q potential_risks exceeds %d items (got %d)", batchIndex, ch.ChunkID, MaxChunkPotentialRisks, n))
		}
		for j, r := range ch.PotentialRisks {
			if n := utf8.RuneCountInString(r.Summary); n > MaxRiskSummaryChars {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q potential_risks[%d].summary exceeds %d characters (got %d)", batchIndex, ch.ChunkID, j, MaxRiskSummaryChars, n))
			}
			if n := utf8.RuneCountInString(r.SuggestedCheck); n > MaxRiskSuggestedCheckChars {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q potential_risks[%d].suggested_check exceeds %d characters (got %d)", batchIndex, ch.ChunkID, j, MaxRiskSuggestedCheckChars, n))
			}
		}
		if n := len(ch.ReviewFocus); n > MaxChunkReviewFocusItems {
			errs = append(errs, fmt.Sprintf("batch %d chunk %q review_focus exceeds %d items (got %d)", batchIndex, ch.ChunkID, MaxChunkReviewFocusItems, n))
		}
		for j, item := range ch.ReviewFocus {
			if n := utf8.RuneCountInString(item); n > MaxReviewFocusItemChars {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q review_focus[%d] exceeds %d characters (got %d)", batchIndex, ch.ChunkID, j, MaxReviewFocusItemChars, n))
			}
		}
		if n := len(ch.RelatedChunksInferred); n > MaxChunkRelatedLinks {
			errs = append(errs, fmt.Sprintf("batch %d chunk %q related_chunks_inferred exceeds %d items (got %d)", batchIndex, ch.ChunkID, MaxChunkRelatedLinks, n))
		}
		for j, link := range ch.RelatedChunksInferred {
			if n := utf8.RuneCountInString(link.TargetHint); n > MaxRelatedTargetHintChars {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q related_chunks_inferred[%d].target_hint exceeds %d characters (got %d)", batchIndex, ch.ChunkID, j, MaxRelatedTargetHintChars, n))
			}
			if n := utf8.RuneCountInString(link.Relation); n > MaxRelatedRelationChars {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q related_chunks_inferred[%d].relation exceeds %d characters (got %d)", batchIndex, ch.ChunkID, j, MaxRelatedRelationChars, n))
			}
		}
		if n := len(ch.Uncertainties); n > MaxChunkUncertainties {
			errs = append(errs, fmt.Sprintf("batch %d chunk %q uncertainties exceeds %d items (got %d)", batchIndex, ch.ChunkID, MaxChunkUncertainties, n))
		}
		for j, item := range ch.Uncertainties {
			if n := utf8.RuneCountInString(item); n > MaxUncertaintyItemChars {
				errs = append(errs, fmt.Sprintf("batch %d chunk %q uncertainties[%d] exceeds %d characters (got %d)", batchIndex, ch.ChunkID, j, MaxUncertaintyItemChars, n))
			}
		}
	}
	return errs
}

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

	errs = append(errs, validateBatchSummaryLimits(expectedBatch.BatchIndex, s)...)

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
		slices.Sort(missing)
		errs = append(errs, fmt.Sprintf("batch %d summary missing chunk_ids: %v", expectedBatch.BatchIndex, missing))
	}

	if len(errs) > 0 {
		return nil, errs, fmt.Errorf("batch %d summary validation failed with %d error(s)", expectedBatch.BatchIndex, len(errs))
	}
	return &s, nil, nil
}

// ValidateBatchInputFiles validates every on-disk Stage 1 batch input file referenced by a batched LLMInput.
// For single-mode inputs it returns (nil, nil).
func ValidateBatchInputFiles(m manifest.Manifest, llm manifest.LLMInput, baseDir string) ([]string, error) {
	if llm.Mode != manifest.LLMModeBatched {
		return nil, nil
	}
	if err := manifest.ValidateLLMInputAgainstManifest(m, llm); err != nil {
		return []string{err.Error()}, err
	}

	root, err := os.OpenRoot(baseDir)
	if err != nil {
		msg := fmt.Sprintf("cannot open artifact root %q: %v", baseDir, err)
		return []string{msg}, err
	}
	defer root.Close()

	var errs []string
	for _, b := range llm.Batching.Batches {
		data, err := readFileUnderRoot(root, b.File)
		if err != nil {
			errs = append(errs, fmt.Sprintf("batch %d missing or unreadable input file %q: %v", b.BatchIndex, b.File, err))
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		var bf manifest.LLMBatchFile
		if err := dec.Decode(&bf); err != nil {
			errs = append(errs, fmt.Sprintf("batch %d input file %q JSON syntax/field error: %v", b.BatchIndex, b.File, err))
			continue
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has unexpected trailing content after JSON object", b.BatchIndex, b.File))
			continue
		}
		if err := schema.ValidateLLMBatch(data); err != nil {
			errs = append(errs, fmt.Sprintf("batch %d input file %q schema validation failed: %v", b.BatchIndex, b.File, err))
		}
		if bf.BatchIndex != b.BatchIndex {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has batch_index %d, expected %d", b.BatchIndex, b.File, bf.BatchIndex, b.BatchIndex))
		}
		if bf.TotalBatches != llm.Batching.TotalBatches {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has total_batches %d, expected %d", b.BatchIndex, b.File, bf.TotalBatches, llm.Batching.TotalBatches))
		}
		if bf.SummaryFile != b.SummaryFile {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has summary_file %q, expected %q", b.BatchIndex, b.File, bf.SummaryFile, b.SummaryFile))
		}
		if bf.ChunkCount != b.ChunkCount {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has chunk_count %d, expected %d", b.BatchIndex, b.File, bf.ChunkCount, b.ChunkCount))
		}
		if len(bf.ChunkIDs) != len(b.ChunkIDs) {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has %d chunk_ids, expected %d", b.BatchIndex, b.File, len(bf.ChunkIDs), len(b.ChunkIDs)))
		} else {
			for j := range b.ChunkIDs {
				if bf.ChunkIDs[j] != b.ChunkIDs[j] {
					errs = append(errs, fmt.Sprintf("batch %d input file %q chunk_ids[%d] is %q, expected %q", b.BatchIndex, b.File, j, bf.ChunkIDs[j], b.ChunkIDs[j]))
				}
			}
		}
		if len(bf.Chunks) != len(b.ChunkIDs) {
			errs = append(errs, fmt.Sprintf("batch %d input file %q has %d chunks, expected %d", b.BatchIndex, b.File, len(bf.Chunks), len(b.ChunkIDs)))
		} else {
			for j := range b.ChunkIDs {
				if bf.Chunks[j].ChunkID != b.ChunkIDs[j] {
					errs = append(errs, fmt.Sprintf("batch %d input file %q chunks[%d].chunk_id is %q, expected %q", b.BatchIndex, b.File, j, bf.Chunks[j].ChunkID, b.ChunkIDs[j]))
				}
			}
		}
	}

	if len(errs) > 0 {
		return errs, fmt.Errorf("batch input validation failed with %d error(s)", len(errs))
	}
	return nil, nil
}

// ValidateAllBatchSummaries validates every Stage 1 batch summary referenced by a batched LLMInput.
// For single-mode inputs it returns (nil, nil, nil).
func ValidateAllBatchSummaries(m manifest.Manifest, llm manifest.LLMInput, baseDir string) ([]BatchSummary, []string, error) {
	if llm.Mode != manifest.LLMModeBatched {
		return nil, nil, nil
	}

	if err := manifest.ValidateLLMInputAgainstManifest(m, llm); err != nil {
		return nil, []string{err.Error()}, errors.New("batch summary validation failed")
	}

	root, err := os.OpenRoot(baseDir)
	if err != nil {
		msg := fmt.Sprintf("cannot open artifact root %q: %v", baseDir, err)
		return nil, []string{msg}, fmt.Errorf("batch summary validation failed: %w", err)
	}
	defer root.Close()

	var errs []string
	summaries := make([]BatchSummary, 0, len(llm.Batching.Batches))
	for _, b := range llm.Batching.Batches {
		if cleaned, err := manifest.ValidateArtifactRelPath(b.File); err != nil {
			errs = append(errs, fmt.Sprintf("batch %d invalid file %q: %v", b.BatchIndex, b.File, err))
		} else if f, err := root.Open(filepath.FromSlash(cleaned)); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Sprintf("batch %d invalid or escaping batch file %q: %v", b.BatchIndex, b.File, err))
			}
		} else {
			_ = f.Close()
		}

		data, err := readFileUnderRoot(root, b.SummaryFile)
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

func readFileUnderRoot(root *os.Root, rel string) ([]byte, error) {
	cleaned, err := manifest.ValidateArtifactRelPath(rel)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(filepath.FromSlash(cleaned))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("path %q is not a regular file", cleaned)
	}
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
