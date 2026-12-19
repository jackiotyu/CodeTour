package tour

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func sampleBatchedInput() (manifest.Manifest, manifest.LLMInput) {
	m := manifest.Manifest{
		SchemaVersion: "1.0",
		Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
		Stats:         manifest.Stats{FilesTotal: 2, ChunksTotal: 2},
		Chunks: []manifest.Chunk{
			{ID: "c_0001", Path: "types.go", Language: "go", Kind: "type", ChangeType: "modified", MappingStatus: manifest.MappingExact},
			{ID: "c_0002", Path: "handler.go", Language: "go", Kind: "function", ChangeType: "modified", MappingStatus: manifest.MappingExact},
		},
	}
	bundle := manifest.BuildLLMInput(m, manifest.LLMInputOptions{BatchSize: 1, MaxBatchChars: 10000})
	return m, bundle.Index
}

func writeBatchSummaryJSON(t *testing.T, path string, s BatchSummary) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func validSummary1() BatchSummary {
	return BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    1,
		TotalBatches:  2,
		Status:        BatchStatusCompleted,
		Chunks: []BatchChunkSummary{
			{
				ChunkID:        "c_0001",
				ChangeIntent:   "Extend request payload struct",
				BehaviorChange: "Adds TenantID field",
				PotentialRisks: []BatchChunkRisk{
					{
						Severity:       "medium",
						Category:       "compatibility",
						Summary:        "Existing callers may omit TenantID",
						SuggestedCheck: "Confirm empty TenantID handling",
						Confidence:     "medium",
					},
				},
				ReviewFocus: []string{"Zero-value behavior"},
				RelatedChunksInferred: []InferredLink{
					{
						TargetChunkID: "c_0002",
						Relation:      "Handler may read the new field",
						Basis:         InferredBasis,
						Confidence:    "low",
					},
				},
				Uncertainties: []string{"External callers not in excerpt"},
			},
		},
	}
}

func validSummary2() BatchSummary {
	return BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    2,
		TotalBatches:  2,
		Status:        BatchStatusCompleted,
		Chunks: []BatchChunkSummary{
			{
				ChunkID:        "c_0002",
				ChangeIntent:   "Validate TenantID in handler",
				BehaviorChange: "Rejects requests without TenantID",
				PotentialRisks: []BatchChunkRisk{},
				ReviewFocus:    []string{"HTTP status code on missing TenantID"},
				RelatedChunksInferred: []InferredLink{
					{
						TargetChunkID: "c_0001",
						Relation:      "Uses TenantID field from request struct",
						Basis:         InferredBasis,
						Confidence:    "medium",
					},
				},
				Uncertainties: []string{},
			},
		},
	}
}

func TestValidateAllBatchSummariesAndCrossBatchOrchestration(t *testing.T) {
	dir := t.TempDir()
	m, llm := sampleBatchedInput()

	writeBatchSummaryJSON(t, filepath.Join(dir, llm.Batching.Batches[0].SummaryFile), validSummary1())
	writeBatchSummaryJSON(t, filepath.Join(dir, llm.Batching.Batches[1].SummaryFile), validSummary2())

	summaries, errs, err := ValidateAllBatchSummaries(m, llm, dir)
	if err != nil {
		t.Fatalf("expected valid summaries, got err=%v errs=%v", err, errs)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(summaries))
	}

	// Cross-batch orchestration tour referencing both chunks together.
	tourJSON := []byte(`{
		"schema_version": "1.0",
		"overview": "Adds TenantID to payload and validates it in handler.",
		"sections": [
			{
				"section_id": "s_001",
				"title": "Tenant validation flow",
				"summary": "Data struct change (c_0001) paired with inferred handler consumer (c_0002).",
				"chunk_ids": ["c_0001", "c_0002"],
				"confidence": "medium"
			}
		],
		"risks": [
			{
				"risk_id": "r_001",
				"severity": "medium",
				"category": "compatibility",
				"title": "Missing TenantID breaks older callers",
				"description": "Handler rejects empty TenantID added to payload.",
				"chunk_ids": ["c_0001", "c_0002"],
				"suggested_check": "Verify all callers send TenantID.",
				"confidence": "medium"
			}
		],
		"questions": []
	}`)

	if _, tErrs, err := Validate(m, tourJSON); err != nil {
		t.Fatalf("expected valid cross-batch tour, got err=%v errs=%v", err, tErrs)
	}
}

func TestValidateAllBatchSummariesRejectsFailedAndMissing(t *testing.T) {
	dir := t.TempDir()
	m, llm := sampleBatchedInput()

	writeBatchSummaryJSON(t, filepath.Join(dir, llm.Batching.Batches[0].SummaryFile), validSummary1())
	// Missing batch 2.
	if _, errs, err := ValidateAllBatchSummaries(m, llm, dir); err == nil || !strings.Contains(strings.Join(errs, " "), "missing") {
		t.Fatalf("expected missing batch summary error, got err=%v errs=%v", err, errs)
	}

	// Failed batch 2.
	failed := BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    2,
		TotalBatches:  2,
		Status:        BatchStatusFailed,
		Error:         "model context exceeded",
		Chunks:        []BatchChunkSummary{},
	}
	writeBatchSummaryJSON(t, filepath.Join(dir, llm.Batching.Batches[1].SummaryFile), failed)
	if _, errs, err := ValidateAllBatchSummaries(m, llm, dir); err == nil || !strings.Contains(strings.Join(errs, " "), "failed analysis") {
		t.Fatalf("expected failed batch error, got err=%v errs=%v", err, errs)
	}
}

func TestValidateBatchSummaryRejectsInvalidCases(t *testing.T) {
	m, llm := sampleBatchedInput()
	b1 := llm.Batching.Batches[0]

	cases := []struct {
		name    string
		json    string
		wantSub string
	}{
		{
			name:    "unknown field",
			json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_0001","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[],"start_line":5}]}`,
			wantSub: "start_line",
		},
		{
			name:    "wrong batch chunk_id",
			json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_0002","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]}]}`,
			wantSub: "not assigned to this batch",
		},
		{
			name:    "fabricated chunk_id",
			json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_9999","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]}]}`,
			wantSub: "unknown chunk_id",
		},
		{
			name:    "fabricated target_chunk_id",
			json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_0001","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[{"target_chunk_id":"c_9999","relation":"rel","basis":"inferred","confidence":"low"}],"uncertainties":[]}]}`,
			wantSub: "unknown target_chunk_id",
		},
		{
			name:    "non-inferred basis",
			json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_0001","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[{"target_chunk_id":"c_0002","relation":"rel","basis":"proven","confidence":"high"}],"uncertainties":[]}]}`,
			wantSub: "inferred",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs, err := ValidateBatchSummary(m, b1, 2, []byte(tc.json))
			if err == nil {
				t.Fatalf("expected error for %q, got nil", tc.name)
			}
			joined := strings.Join(errs, " | ")
			if !strings.Contains(joined, tc.wantSub) {
				t.Errorf("expected error containing %q, got %q", tc.wantSub, joined)
			}
		})
	}
}
