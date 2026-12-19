package tour

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

func sampleBatchedBundle() (manifest.Manifest, manifest.LLMInputBundle) {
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
	return m, bundle
}

func sampleBatchedInput() (manifest.Manifest, manifest.LLMInput) {
	m, bundle := sampleBatchedBundle()
	return m, bundle.Index
}

func writeBatchFileJSON(t *testing.T, path string, bf manifest.LLMBatchFile) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(bf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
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
		{
			name:    "malformed json",
			json:    `{"schema_version":"1.0",`,
			wantSub: "JSON syntax/field error",
		},
		{
			name:    "trailing content after json",
			json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_0001","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]}]} {"extra":1}`,
			wantSub: "trailing content",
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

// Local test constants mirroring schemas/batch-summary.schema.json limits.
const (
	testMaxBatchSummaryErrorChars   = 500
	testMaxBatchNotesChars          = 1000
	testMaxChunkChangeIntentChars   = 300
	testMaxChunkBehaviorChangeChars = 400
	testMaxChunkPotentialRisks      = 5
	testMaxRiskSummaryChars         = 300
	testMaxRiskSuggestedCheckChars  = 300
	testMaxChunkReviewFocusItems    = 5
	testMaxReviewFocusItemChars     = 200
	testMaxChunkRelatedLinks        = 8
	testMaxRelatedTargetHintChars   = 200
	testMaxRelatedRelationChars     = 240
	testMaxChunkUncertainties       = 5
	testMaxUncertaintyItemChars     = 200
)

func makeBoundarySummary() BatchSummary {
	risks := make([]BatchChunkRisk, testMaxChunkPotentialRisks)
	for i := range risks {
		risks[i] = BatchChunkRisk{
			Severity:       "medium",
			Category:       "correctness",
			Summary:        strings.Repeat("风", testMaxRiskSummaryChars),
			SuggestedCheck: strings.Repeat("查", testMaxRiskSuggestedCheckChars),
			Confidence:     "medium",
		}
	}
	focus := make([]string, testMaxChunkReviewFocusItems)
	for i := range focus {
		focus[i] = strings.Repeat("点", testMaxReviewFocusItemChars)
	}
	links := make([]InferredLink, testMaxChunkRelatedLinks)
	for i := range links {
		links[i] = InferredLink{
			TargetHint: strings.Repeat("目", testMaxRelatedTargetHintChars),
			Relation:   strings.Repeat("关", testMaxRelatedRelationChars),
			Basis:      InferredBasis,
			Confidence: "low",
		}
	}
	uncertainties := make([]string, testMaxChunkUncertainties)
	for i := range uncertainties {
		uncertainties[i] = strings.Repeat("疑", testMaxUncertaintyItemChars)
	}
	return BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    1,
		TotalBatches:  2,
		Status:        BatchStatusCompleted,
		BatchNotes:    strings.Repeat("注", testMaxBatchNotesChars),
		Chunks: []BatchChunkSummary{
			{
				ChunkID:               "c_0001",
				ChangeIntent:          strings.Repeat("意", testMaxChunkChangeIntentChars),
				BehaviorChange:        strings.Repeat("变", testMaxChunkBehaviorChangeChars),
				PotentialRisks:        risks,
				ReviewFocus:           focus,
				RelatedChunksInferred: links,
				Uncertainties:         uncertainties,
			},
		},
	}
}

func TestBatchSummarySchemaSizeLimits(t *testing.T) {
	m, llm := sampleBatchedInput()
	b1 := llm.Batching.Batches[0]

	// Exact boundary values pass BOTH schema.ValidateBatchSummary and ValidateBatchSummary (including multi-byte UTF-8 CJK runes).
	boundary := makeBoundarySummary()
	data, err := json.Marshal(boundary)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateBatchSummary(data); err != nil {
		t.Fatalf("boundary summary failed schema validation: %v", err)
	}
	if _, errs, err := ValidateBatchSummary(m, b1, 2, data); err != nil {
		t.Fatalf("boundary summary failed ValidateBatchSummary: err=%v errs=%v", err, errs)
	}

	// Failed summary with exact max error length passes schema and only reports failed analysis.
	failedBoundary := BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    1,
		TotalBatches:  2,
		Status:        BatchStatusFailed,
		Error:         strings.Repeat("错", testMaxBatchSummaryErrorChars),
		Chunks:        []BatchChunkSummary{},
	}
	failedData, err := json.Marshal(failedBoundary)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateBatchSummary(failedData); err != nil {
		t.Fatalf("failed boundary summary failed schema validation: %v", err)
	}
	if _, errs, err := ValidateBatchSummary(m, b1, 2, failedData); err == nil {
		t.Fatalf("expected failed analysis error for failed boundary summary")
	} else if strings.Contains(strings.Join(errs, " | "), "schema validation failed") {
		t.Fatalf("failed boundary summary unexpectedly failed schema validation: %v", errs)
	}

	cases := []struct {
		name    string
		mutate  func(s *BatchSummary)
		wantSub string
	}{
		{
			name: "error exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Status = BatchStatusFailed
				s.Error = strings.Repeat("错", testMaxBatchSummaryErrorChars+1)
				s.Chunks = []BatchChunkSummary{}
			},
			wantSub: "error",
		},
		{
			name: "batch_notes exceeds limit",
			mutate: func(s *BatchSummary) {
				s.BatchNotes = strings.Repeat("注", testMaxBatchNotesChars+1)
			},
			wantSub: "batch_notes",
		},
		{
			name: "change_intent exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].ChangeIntent = strings.Repeat("意", testMaxChunkChangeIntentChars+1)
			},
			wantSub: "change_intent",
		},
		{
			name: "behavior_change exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].BehaviorChange = strings.Repeat("变", testMaxChunkBehaviorChangeChars+1)
			},
			wantSub: "behavior_change",
		},
		{
			name: "potential_risks count exceeds limit",
			mutate: func(s *BatchSummary) {
				extra := s.Chunks[0].PotentialRisks[0]
				s.Chunks[0].PotentialRisks = append(s.Chunks[0].PotentialRisks, extra)
			},
			wantSub: "potential_risks",
		},
		{
			name: "risk summary exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].PotentialRisks[0].Summary = strings.Repeat("风", testMaxRiskSummaryChars+1)
			},
			wantSub: "summary",
		},
		{
			name: "risk suggested_check exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].PotentialRisks[0].SuggestedCheck = strings.Repeat("查", testMaxRiskSuggestedCheckChars+1)
			},
			wantSub: "suggested_check",
		},
		{
			name: "review_focus count exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].ReviewFocus = append(s.Chunks[0].ReviewFocus, "x")
			},
			wantSub: "review_focus",
		},
		{
			name: "review_focus item exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].ReviewFocus[0] = strings.Repeat("点", testMaxReviewFocusItemChars+1)
			},
			wantSub: "review_focus",
		},
		{
			name: "related_chunks_inferred count exceeds limit",
			mutate: func(s *BatchSummary) {
				extra := s.Chunks[0].RelatedChunksInferred[0]
				s.Chunks[0].RelatedChunksInferred = append(s.Chunks[0].RelatedChunksInferred, extra)
			},
			wantSub: "related_chunks_inferred",
		},
		{
			name: "related target_hint exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].RelatedChunksInferred[0].TargetHint = strings.Repeat("目", testMaxRelatedTargetHintChars+1)
			},
			wantSub: "target_hint",
		},
		{
			name: "related relation exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].RelatedChunksInferred[0].Relation = strings.Repeat("关", testMaxRelatedRelationChars+1)
			},
			wantSub: "relation",
		},
		{
			name: "uncertainties count exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].Uncertainties = append(s.Chunks[0].Uncertainties, "x")
			},
			wantSub: "uncertainties",
		},
		{
			name: "uncertainties item exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].Uncertainties[0] = strings.Repeat("疑", testMaxUncertaintyItemChars+1)
			},
			wantSub: "uncertainties",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := makeBoundarySummary()
			tc.mutate(&s)
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			schemaErr := schema.ValidateBatchSummary(raw)
			if schemaErr == nil {
				t.Errorf("schema.ValidateBatchSummary unexpectedly passed for %q", tc.name)
			} else if !strings.Contains(schemaErr.Error(), tc.wantSub) {
				t.Errorf("schema.ValidateBatchSummary expected error containing %q, got %v", tc.wantSub, schemaErr)
			}
			_, errs, err := ValidateBatchSummary(m, b1, 2, raw)
			if err == nil {
				t.Errorf("ValidateBatchSummary unexpectedly passed for %q", tc.name)
			}
			joined := strings.Join(errs, " | ")
			if !strings.Contains(joined, "schema validation failed") || !strings.Contains(joined, tc.wantSub) {
				t.Errorf("ValidateBatchSummary expected schema error containing %q, got %v", tc.wantSub, errs)
			}
		})
	}
}

func TestReadFileUnderDirPathSafety(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := t.TempDir()

	// Valid target inside baseDir.
	validRel := "batch-summaries/batch_001.summary.json"
	validFull := filepath.Join(baseDir, filepath.FromSlash(validRel))
	if err := os.MkdirAll(filepath.Dir(validFull), 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"ok":true}`)
	if err := os.WriteFile(validFull, want, 0o644); err != nil {
		t.Fatal(err)
	}

	// Secret outside baseDir.
	outsideFile := filepath.Join(outsideDir, "secret.json")
	if err := os.WriteFile(outsideFile, []byte(`{"secret":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Single-hop file symlink -> outside file.
	if err := os.Symlink(outsideFile, filepath.Join(baseDir, "sym_file.json")); err != nil {
		t.Fatal(err)
	}
	// Single-hop dir symlink -> outside dir.
	if err := os.Symlink(outsideDir, filepath.Join(baseDir, "sym_dir")); err != nil {
		t.Fatal(err)
	}
	// Nested file symlink -> single-hop file symlink -> outside file.
	if err := os.Symlink(filepath.Join(baseDir, "sym_file.json"), filepath.Join(baseDir, "nested_file.json")); err != nil {
		t.Fatal(err)
	}
	// Nested dir symlink -> single-hop dir symlink -> outside dir.
	if err := os.Symlink(filepath.Join(baseDir, "sym_dir"), filepath.Join(baseDir, "nested_dir")); err != nil {
		t.Fatal(err)
	}

	// Normal and ./ prefixed relative paths pass.
	for _, rel := range []string{validRel, "./" + validRel} {
		got, err := readFileUnderDir(baseDir, rel)
		if err != nil {
			t.Errorf("readFileUnderDir(%q) unexpected error: %v", rel, err)
		}
		if string(got) != string(want) {
			t.Errorf("readFileUnderDir(%q) = %q, want %q", rel, got, want)
		}
	}

	rejected := []string{
		"../secret.json",
		"batch-summaries/../../secret.json",
		"/etc/passwd",
		outsideFile,
		"sym_file.json",
		"sym_dir/secret.json",
		"nested_file.json",
		"nested_dir/secret.json",
		`..\secret.json`,
		`batch-summaries\batch_001.summary.json`,
		`C:\secret.json`,
		`C:/secret.json`,
		`C:secret.json`,
		`\\server\share\secret.json`,
		"batch-summaries", // directory target
	}
	for _, rel := range rejected {
		if _, err := readFileUnderDir(baseDir, rel); err == nil {
			t.Errorf("readFileUnderDir(%q) expected error, got nil", rel)
		}
	}
}

func TestValidateAllBatchSummariesRejectsEscapingBatchFileSymlink(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := t.TempDir()
	m, llm := sampleBatchedInput()

	writeBatchSummaryJSON(t, filepath.Join(baseDir, llm.Batching.Batches[0].SummaryFile), validSummary1())
	writeBatchSummaryJSON(t, filepath.Join(baseDir, llm.Batching.Batches[1].SummaryFile), validSummary2())

	outsideBatch := filepath.Join(outsideDir, "batch_001.json")
	if err := os.WriteFile(outsideBatch, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	batchPath := filepath.Join(baseDir, filepath.FromSlash(llm.Batching.Batches[0].File))
	if err := os.MkdirAll(filepath.Dir(batchPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideBatch, batchPath); err != nil {
		t.Fatal(err)
	}

	if _, errs, err := ValidateAllBatchSummaries(m, llm, baseDir); err == nil {
		t.Fatalf("expected error for escaping b.File symlink, got nil")
	} else if !strings.Contains(strings.Join(errs, " | "), "escaping") {
		t.Errorf("expected escaping error, got %v", errs)
	}
}

func TestValidateBatchInputFiles(t *testing.T) {
	t.Run("valid batch files pass", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		for i, bf := range bundle.Batches {
			writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[i].File)), bf)
		}
		if errs, err := ValidateBatchInputFiles(m, bundle.Index, dir); err != nil {
			t.Fatalf("expected valid batch input files, got err=%v errs=%v", err, errs)
		}
	})

	t.Run("swapped chunk fails", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		b0 := bundle.Batches[0]
		b0.ChunkIDs = []string{"c_0002"}
		b0.Chunks[0].ChunkID = "c_0002"
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File)), b0)
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		if _, err := ValidateBatchInputFiles(m, bundle.Index, dir); err == nil {
			t.Fatal("expected error for swapped chunk in batch file, got nil")
		}
	})

	t.Run("missing chunk fails", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		b0 := bundle.Batches[0]
		b0.Chunks = nil
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File)), b0)
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		if _, err := ValidateBatchInputFiles(m, bundle.Index, dir); err == nil {
			t.Fatal("expected error for missing chunk in batch file, got nil")
		}
	})

	t.Run("unknown field fails", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		p0 := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		writeBatchFileJSON(t, p0, bundle.Batches[0])
		raw, err := os.ReadFile(p0)
		if err != nil {
			t.Fatal(err)
		}
		tampered := strings.Replace(string(raw), `"schema_version": "1.0"`, `"schema_version": "1.0", "extra": true`, 1)
		if err := os.WriteFile(p0, []byte(tampered), 0o644); err != nil {
			t.Fatal(err)
		}
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		if _, err := ValidateBatchInputFiles(m, bundle.Index, dir); err == nil {
			t.Fatal("expected error for unknown field in batch file, got nil")
		}
	})

	t.Run("symlink escaping baseDir fails", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		m, bundle := sampleBatchedBundle()
		outPath := filepath.Join(outside, "batch_001.json")
		writeBatchFileJSON(t, outPath, bundle.Batches[0])
		p0 := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		if err := os.MkdirAll(filepath.Dir(p0), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outPath, p0); err != nil {
			t.Fatal(err)
		}
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		if _, err := ValidateBatchInputFiles(m, bundle.Index, dir); err == nil {
			t.Fatal("expected error for symlink escaping baseDir, got nil")
		}
	})

	t.Run("malformed json fails", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		p0 := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		if err := os.MkdirAll(filepath.Dir(p0), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p0, []byte(`{"schema_version":"1.0",`), 0o644); err != nil {
			t.Fatal(err)
		}
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		errs, err := ValidateBatchInputFiles(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for malformed batch input JSON, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), "JSON syntax/field error") {
			t.Errorf("expected JSON syntax/field error, got %v", errs)
		}
	})

	t.Run("trailing content fails", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		p0 := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		writeBatchFileJSON(t, p0, bundle.Batches[0])
		raw, err := os.ReadFile(p0)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p0, append(raw, []byte(` {"trailing":true}`)...), 0o644); err != nil {
			t.Fatal(err)
		}
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		errs, err := ValidateBatchInputFiles(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for trailing JSON content, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), "trailing content") {
			t.Errorf("expected trailing content error, got %v", errs)
		}
	})

	t.Run("non-regular file directory fails", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		p0 := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		if err := os.MkdirAll(p0, 0o755); err != nil {
			t.Fatal(err)
		}
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
		errs, err := ValidateBatchInputFiles(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for directory at b.File, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), "not a regular file") {
			t.Errorf("expected not a regular file error, got %v", errs)
		}
	})

	t.Run("tampered chunk content preserving chunk_id fails", func(t *testing.T) {
		richManifest := manifest.Manifest{
			SchemaVersion: "1.0",
			Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
			Stats:         manifest.Stats{FilesTotal: 2, ChunksTotal: 2},
			Chunks: []manifest.Chunk{
				{
					ID:            "c_0001",
					Path:          "types.go",
					Language:      "go",
					Kind:          "type",
					Symbol:        "RequestPayload",
					ChangeType:    "modified",
					MappingStatus: manifest.MappingExact,
					DiffHunks: []manifest.DiffHunk{
						{
							Lines: []manifest.DiffLine{
								{Type: "context", Code: "type RequestPayload struct {"},
								{Type: "added", Code: "    TenantID string"},
							},
						},
					},
				},
				{
					ID:            "c_0002",
					Path:          "handler.go",
					Language:      "go",
					Kind:          "function",
					Symbol:        "Handle",
					ChangeType:    "modified",
					MappingStatus: manifest.MappingExact,
				},
			},
		}
		richBundle := manifest.BuildLLMInput(richManifest, manifest.LLMInputOptions{BatchSize: 1, MaxBatchChars: 10000})

		tamperCases := []struct {
			name      string
			fieldName string
			mutate    func(ch *manifest.LLMChunk)
		}{
			{"path", "path", func(ch *manifest.LLMChunk) { ch.Path = "other.go" }},
			{"symbol", "symbol", func(ch *manifest.LLMChunk) { ch.Symbol = "TamperedSymbol" }},
			{"language", "language", func(ch *manifest.LLMChunk) { ch.Language = "python" }},
			{"kind", "kind", func(ch *manifest.LLMChunk) { ch.Kind = "function" }},
			{"change_type", "change_type", func(ch *manifest.LLMChunk) { ch.ChangeType = "added" }},
			{"mapping_status", "mapping_status", func(ch *manifest.LLMChunk) { ch.MappingStatus = manifest.MappingFallback }},
			{"diff_excerpt code", "diff_excerpt[1]", func(ch *manifest.LLMChunk) { ch.DiffExcerpt[1].Code = "    Admin bool" }},
			{"diff_excerpt type", "diff_excerpt[1]", func(ch *manifest.LLMChunk) { ch.DiffExcerpt[1].Type = "removed" }},
			{"diff_excerpt length", "diff_excerpt length", func(ch *manifest.LLMChunk) { ch.DiffExcerpt = ch.DiffExcerpt[:1] }},
			{"is_binary", "is_binary", func(ch *manifest.LLMChunk) { ch.IsBinary = true }},
			{"truncated", "truncated", func(ch *manifest.LLMChunk) { ch.Truncated = true }},
			{"total_diff_lines", "total_diff_lines", func(ch *manifest.LLMChunk) { ch.TotalDiffLines = 99 }},
			{"excerpt_chars", "excerpt_chars", func(ch *manifest.LLMChunk) { ch.ExcerptChars = 999 }},
		}

		for _, tc := range tamperCases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				bf0 := richBundle.Batches[0]
				chunksCopy := append([]manifest.LLMChunk(nil), bf0.Chunks...)
				chunksCopy[0].DiffExcerpt = append([]manifest.LLMDiffLine(nil), chunksCopy[0].DiffExcerpt...)
				bf0.Chunks = chunksCopy
				tc.mutate(&bf0.Chunks[0])
				if bf0.Chunks[0].ChunkID != "c_0001" {
					t.Fatalf("test setup must preserve chunk_id")
				}
				writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(richBundle.Index.Batching.Batches[0].File)), bf0)
				writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(richBundle.Index.Batching.Batches[1].File)), richBundle.Batches[1])

				errs, err := ValidateBatchInputFiles(richManifest, richBundle.Index, dir)
				if err == nil {
					t.Fatalf("expected error for tampered %s, got nil", tc.name)
				}
				joined := strings.Join(errs, " | ")
				for _, want := range []string{"batch 1", `"c_0001"`, tc.fieldName} {
					if !strings.Contains(joined, want) {
						t.Errorf("expected error containing %q for tampered %s, got %q", want, tc.name, joined)
					}
				}
			})
		}
	})
}

func TestValidateAllBatchSummariesRejectsNonRegularFiles(t *testing.T) {
	t.Run("directory at b.File", func(t *testing.T) {
		baseDir := t.TempDir()
		m, llm := sampleBatchedInput()
		writeBatchSummaryJSON(t, filepath.Join(baseDir, filepath.FromSlash(llm.Batching.Batches[0].SummaryFile)), validSummary1())
		writeBatchSummaryJSON(t, filepath.Join(baseDir, filepath.FromSlash(llm.Batching.Batches[1].SummaryFile)), validSummary2())
		if err := os.MkdirAll(filepath.Join(baseDir, filepath.FromSlash(llm.Batching.Batches[0].File)), 0o755); err != nil {
			t.Fatal(err)
		}

		_, errs, err := ValidateAllBatchSummaries(m, llm, baseDir)
		if err == nil {
			t.Fatal("expected error for directory at b.File, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), "not a regular file") {
			t.Errorf("expected not a regular file error, got %v", errs)
		}
	})

	t.Run("directory at b.SummaryFile", func(t *testing.T) {
		baseDir := t.TempDir()
		m, llm := sampleBatchedInput()
		if err := os.MkdirAll(filepath.Join(baseDir, filepath.FromSlash(llm.Batching.Batches[0].SummaryFile)), 0o755); err != nil {
			t.Fatal(err)
		}
		writeBatchSummaryJSON(t, filepath.Join(baseDir, filepath.FromSlash(llm.Batching.Batches[1].SummaryFile)), validSummary2())

		_, errs, err := ValidateAllBatchSummaries(m, llm, baseDir)
		if err == nil {
			t.Fatal("expected error for directory at b.SummaryFile, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), "not a regular file") {
			t.Errorf("expected not a regular file error, got %v", errs)
		}
	})
}

func TestValidateBatchedArtifacts(t *testing.T) {
	writeAllValid := func(t *testing.T, dir string, bundle manifest.LLMInputBundle) {
		t.Helper()
		for i, bf := range bundle.Batches {
			writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[i].File)), bf)
		}
		writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].SummaryFile)), validSummary1())
		writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].SummaryFile)), validSummary2())
	}

	t.Run("valid end-to-end", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		writeAllValid(t, dir, bundle)

		summaries, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err != nil {
			t.Fatalf("expected valid batched artifacts, got err=%v errs=%v", err, errs)
		}
		if len(summaries) != 2 {
			t.Fatalf("expected 2 summaries, got %d", len(summaries))
		}
	})

	t.Run("tampered batch file chunk content", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		writeAllValid(t, dir, bundle)
		bf0 := bundle.Batches[0]
		bf0.Chunks = append([]manifest.LLMChunk(nil), bf0.Chunks...)
		bf0.Chunks[0].Path = "tampered.go"
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File)), bf0)

		_, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for tampered batch file, got nil")
		}
		joined := strings.Join(errs, " | ")
		if !strings.Contains(joined, "batch 1") || !strings.Contains(joined, `"c_0001"`) || !strings.Contains(joined, "path") {
			t.Errorf("expected batch 1 chunk path mismatch error, got %v", errs)
		}
	})

	t.Run("escaping symlink at b.File produces single error", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		m, bundle := sampleBatchedBundle()
		writeAllValid(t, dir, bundle)

		outBatch := filepath.Join(outside, "batch_001.json")
		writeBatchFileJSON(t, outBatch, bundle.Batches[0])
		b0Path := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		if err := os.Remove(b0Path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outBatch, b0Path); err != nil {
			t.Fatal(err)
		}

		_, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for escaping symlink at b.File, got nil")
		}
		count := 0
		for _, e := range errs {
			if strings.Contains(e, bundle.Index.Batching.Batches[0].File) {
				count++
			}
		}
		if count != 1 {
			t.Errorf("expected exactly 1 error for %q (no duplicate open/error), got %d: %v", bundle.Index.Batching.Batches[0].File, count, errs)
		}
	})

	t.Run("escaping symlink at b.SummaryFile", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		m, bundle := sampleBatchedBundle()
		writeAllValid(t, dir, bundle)

		outSum := filepath.Join(outside, "batch_001.summary.json")
		writeBatchSummaryJSON(t, outSum, validSummary1())
		s0Path := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].SummaryFile))
		if err := os.Remove(s0Path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outSum, s0Path); err != nil {
			t.Fatal(err)
		}

		_, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for escaping symlink at b.SummaryFile, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), bundle.Index.Batching.Batches[0].SummaryFile) {
			t.Errorf("expected error mentioning %q, got %v", bundle.Index.Batching.Batches[0].SummaryFile, errs)
		}
	})

	t.Run("non-regular file directory", func(t *testing.T) {
		dir := t.TempDir()
		m, bundle := sampleBatchedBundle()
		writeAllValid(t, dir, bundle)

		b0Path := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
		if err := os.Remove(b0Path); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(b0Path, 0o755); err != nil {
			t.Fatal(err)
		}

		_, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err == nil {
			t.Fatal("expected error for directory at b.File, got nil")
		}
		if !strings.Contains(strings.Join(errs, " | "), "not a regular file") {
			t.Errorf("expected not a regular file error, got %v", errs)
		}
	})
}

func TestTamperedBatchFileEstimatedCharsAndConstraints(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(bf *manifest.LLMBatchFile)
		wantSub string
	}{
		{"estimated_chars", func(bf *manifest.LLMBatchFile) { bf.EstimatedChars++ }, "estimated_chars"},
		{"allowed_chunk_ids_only", func(bf *manifest.LLMBatchFile) { bf.Constraints.AllowedChunkIDsOnly = false }, "constraints"},
		{"require_all_chunks", func(bf *manifest.LLMBatchFile) { bf.Constraints.RequireAllChunks = false }, "constraints"},
		{"no_line_numbers", func(bf *manifest.LLMBatchFile) { bf.Constraints.NoLineNumbers = false }, "constraints"},
		{"no_duplicate_chunks", func(bf *manifest.LLMBatchFile) { bf.Constraints.NoDuplicateChunks = false }, "constraints"},
		{"inferred_cross_batch_only", func(bf *manifest.LLMBatchFile) { bf.Constraints.InferredCrossBatchOnly = false }, "constraints"},
		{"fail_on_batch_error", func(bf *manifest.LLMBatchFile) { bf.Constraints.FailOnBatchError = false }, "constraints"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			m, bundle := sampleBatchedBundle()
			bf0 := bundle.Batches[0]
			tc.mutate(&bf0)
			writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File)), bf0)
			writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])
			writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].SummaryFile)), validSummary1())
			writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].SummaryFile)), validSummary2())

			if errs, err := ValidateBatchInputFiles(m, bundle.Index, dir); err == nil {
				t.Fatalf("ValidateBatchInputFiles: expected error for tampered %s, got nil", tc.name)
			} else if !strings.Contains(strings.Join(errs, " | "), tc.wantSub) {
				t.Errorf("ValidateBatchInputFiles: expected error containing %q, got %v", tc.wantSub, errs)
			}

			if _, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir); err == nil {
				t.Fatalf("ValidateBatchedArtifacts: expected error for tampered %s, got nil", tc.name)
			} else if !strings.Contains(strings.Join(errs, " | "), tc.wantSub) {
				t.Errorf("ValidateBatchedArtifacts: expected error containing %q, got %v", tc.wantSub, errs)
			}
		})
	}
}

func TestDuplicateJSONKeysInBatchSummaryAndInputFiles(t *testing.T) {
	m, bundle := sampleBatchedBundle()
	b1 := bundle.Index.Batching.Batches[0]

	t.Run("summary duplicate keys", func(t *testing.T) {
		cases := []struct {
			name    string
			json    string
			wantSub string
		}{
			{
				name:    "top_level_duplicate_status",
				json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"failed","status":"completed","chunks":[{"chunk_id":"c_0001","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]}]}`,
				wantSub: "duplicate JSON key",
			},
			{
				name:    "nested_duplicate_chunk_id",
				json:    `{"schema_version":"1.0","batch_index":1,"total_batches":2,"status":"completed","chunks":[{"chunk_id":"c_9999","chunk_id":"c_0001","change_intent":"i","behavior_change":"b","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]}]}`,
				wantSub: "duplicate JSON key",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, errs, err := ValidateBatchSummary(m, b1, 2, []byte(tc.json))
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				if !strings.Contains(strings.Join(errs, " | "), tc.wantSub) {
					t.Errorf("expected error containing %q, got %v", tc.wantSub, errs)
				}
			})
		}
	})

	t.Run("valid multi-chunk summary with same field names passes", func(t *testing.T) {
		singleBatch := manifest.LLMBatch{
			BatchIndex: 1,
			ChunkCount: 2,
			ChunkIDs:   []string{"c_0001", "c_0002"},
		}
		raw := `{"schema_version":"1.0","batch_index":1,"total_batches":1,"status":"completed","chunks":[
			{"chunk_id":"c_0001","change_intent":"i1","behavior_change":"b1","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]},
			{"chunk_id":"c_0002","change_intent":"i2","behavior_change":"b2","potential_risks":[],"review_focus":[],"related_chunks_inferred":[],"uncertainties":[]}
		]}`
		if _, errs, err := ValidateBatchSummary(m, singleBatch, 1, []byte(raw)); err != nil {
			t.Fatalf("expected valid multi-chunk summary, got err=%v errs=%v", err, errs)
		}
	})

	t.Run("batch input file duplicate keys", func(t *testing.T) {
		cases := []struct {
			name   string
			oldStr string
			newStr string
		}{
			{
				name:   "top_level_duplicate",
				oldStr: `"schema_version": "1.0"`,
				newStr: `"schema_version": "1.0", "schema_version": "1.0"`,
			},
			{
				name:   "nested_duplicate_in_constraints",
				oldStr: `"no_line_numbers": true`,
				newStr: `"no_line_numbers": false, "no_line_numbers": true`,
			},
			{
				name:   "nested_duplicate_in_chunks_0",
				oldStr: `"chunk_id": "c_0001"`,
				newStr: `"chunk_id": "c_9999", "chunk_id": "c_0001"`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				p0 := filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File))
				writeBatchFileJSON(t, p0, bundle.Batches[0])
				raw, err := os.ReadFile(p0)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(raw), tc.oldStr) {
					t.Fatalf("test setup: %q not found in batch file JSON", tc.oldStr)
				}
				tampered := strings.Replace(string(raw), tc.oldStr, tc.newStr, 1)
				if err := os.WriteFile(p0, []byte(tampered), 0o644); err != nil {
					t.Fatal(err)
				}
				writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bundle.Batches[1])

				errs, err := ValidateBatchInputFiles(m, bundle.Index, dir)
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				if !strings.Contains(strings.Join(errs, " | "), "duplicate JSON key") {
					t.Errorf("expected duplicate JSON key error, got %v", errs)
				}
			})
		}
	})
}

func TestMultiBatchSimultaneousCorruption(t *testing.T) {
	dir := t.TempDir()
	m, bundle := sampleBatchedBundle()

	bf0 := bundle.Batches[0]
	bf0.Chunks = append([]manifest.LLMChunk(nil), bf0.Chunks...)
	bf0.Chunks[0].Path = "corrupted_1.go"
	bf1 := bundle.Batches[1]
	bf1.Chunks = append([]manifest.LLMChunk(nil), bf1.Chunks...)
	bf1.Chunks[0].Path = "corrupted_2.go"
	writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].File)), bf0)
	writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bf1)

	s1 := validSummary1()
	s1.Status = BatchStatusFailed
	s1.Error = "fail 1"
	s1.Chunks = []BatchChunkSummary{}
	s2 := validSummary2()
	s2.Status = BatchStatusFailed
	s2.Error = "fail 2"
	s2.Chunks = []BatchChunkSummary{}
	writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].SummaryFile)), s1)
	writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].SummaryFile)), s2)

	assertBoth := func(label string, errs []string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected errors, got nil", label)
		}
		joined := strings.Join(errs, " | ")
		if !strings.Contains(joined, "batch 1") || !strings.Contains(joined, "batch 2") {
			t.Errorf("%s: expected errors referencing both batch 1 and batch 2, got %v", label, errs)
		}
	}

	errs, err := ValidateBatchInputFiles(m, bundle.Index, dir)
	assertBoth("ValidateBatchInputFiles", errs, err)

	_, errs, err = ValidateBatchedArtifacts(m, bundle.Index, dir)
	assertBoth("ValidateBatchedArtifacts", errs, err)
}

func TestPartialBatchReadFailureContinuation(t *testing.T) {
	dir := t.TempDir()
	m, bundle := sampleBatchedBundle()

	// Intentionally leave batch_001.json missing (do not write it).
	// Tamper batch_002.json.
	bf1 := bundle.Batches[1]
	bf1.EstimatedChars += 42
	writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].File)), bf1)

	// Tamper both summaries.
	s1 := validSummary1()
	s1.Status = BatchStatusFailed
	s1.Error = "batch 1 failed"
	s1.Chunks = []BatchChunkSummary{}
	s2 := validSummary2()
	s2.Status = BatchStatusFailed
	s2.Error = "batch 2 failed"
	s2.Chunks = []BatchChunkSummary{}
	writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].SummaryFile)), s1)
	writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].SummaryFile)), s2)

	assertBoth := func(label string, errs []string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected errors, got nil", label)
		}
		joined := strings.Join(errs, " | ")
		if !strings.Contains(joined, "batch 1") || !strings.Contains(joined, "batch 2") {
			t.Errorf("%s: expected errors from both batch 1 and batch 2, got %v", label, errs)
		}
	}

	errs, err := ValidateBatchInputFiles(m, bundle.Index, dir)
	assertBoth("ValidateBatchInputFiles", errs, err)

	_, errs, err = ValidateAllBatchSummaries(m, bundle.Index, dir)
	assertBoth("ValidateAllBatchSummaries", errs, err)

	_, errs, err = ValidateBatchedArtifacts(m, bundle.Index, dir)
	assertBoth("ValidateBatchedArtifacts", errs, err)
}

func TestCustomMaxLineCharsUnicodeEndToEnd(t *testing.T) {
	m := manifest.Manifest{
		SchemaVersion: "1.0",
		Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
		Stats:         manifest.Stats{FilesTotal: 2, ChunksTotal: 2},
		Chunks: []manifest.Chunk{
			{
				ID:            "c_0001",
				Path:          "types.go",
				Language:      "go",
				Kind:          "type",
				ChangeType:    "modified",
				MappingStatus: manifest.MappingExact,
				DiffHunks: []manifest.DiffHunk{
					{Lines: []manifest.DiffLine{{Type: "added", Code: strings.Repeat("你🚀", 25)}}},
				},
			},
			{
				ID:            "c_0002",
				Path:          "handler.go",
				Language:      "go",
				Kind:          "function",
				ChangeType:    "modified",
				MappingStatus: manifest.MappingExact,
				DiffHunks: []manifest.DiffHunk{
					{Lines: []manifest.DiffLine{{Type: "added", Code: strings.Repeat("好🎉", 25)}}},
				},
			},
		},
	}

	bundle := manifest.BuildLLMInput(m, manifest.LLMInputOptions{
		BatchSize:     1,
		MaxBatchChars: 10000,
		MaxLineChars:  20,
	})
	if bundle.Index.Mode != manifest.LLMModeBatched || len(bundle.Batches) != 2 {
		t.Fatalf("expected batched mode with 2 batches, got mode=%s batches=%d", bundle.Index.Mode, len(bundle.Batches))
	}

	dir := t.TempDir()
	for i, bf := range bundle.Batches {
		writeBatchFileJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[i].File)), bf)
	}
	writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[0].SummaryFile)), validSummary1())
	writeBatchSummaryJSON(t, filepath.Join(dir, filepath.FromSlash(bundle.Index.Batching.Batches[1].SummaryFile)), validSummary2())

	if errs, err := ValidateBatchInputFiles(m, bundle.Index, dir); err != nil {
		t.Fatalf("ValidateBatchInputFiles failed: err=%v errs=%v", err, errs)
	}
	if _, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir); err != nil {
		t.Fatalf("ValidateBatchedArtifacts failed: err=%v errs=%v", err, errs)
	}
}

func TestSingleModeBoundaryReturnsNil(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		m    manifest.Manifest
	}{
		{
			name: "zero_chunks",
			m: manifest.Manifest{
				SchemaVersion: "1.0",
				Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{}},
				Stats:         manifest.Stats{},
				Chunks:        nil,
			},
		},
		{
			name: "one_chunk_single_mode",
			m: manifest.Manifest{
				SchemaVersion: "1.0",
				Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
				Stats:         manifest.Stats{FilesTotal: 1, ChunksTotal: 1},
				Chunks: []manifest.Chunk{
					{ID: "c_0001", Path: "a.go", Language: "go", Kind: "function", ChangeType: "modified", MappingStatus: manifest.MappingExact},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bundle := manifest.BuildLLMInput(tc.m, manifest.LLMInputOptions{})
			if bundle.Index.Mode != manifest.LLMModeSingle {
				t.Fatalf("expected single mode, got %q", bundle.Index.Mode)
			}
			if errs, err := ValidateBatchInputFiles(tc.m, bundle.Index, dir); err != nil || errs != nil {
				t.Errorf("ValidateBatchInputFiles = (%v, %v), want (nil, nil)", errs, err)
			}
			if summaries, errs, err := ValidateAllBatchSummaries(tc.m, bundle.Index, dir); err != nil || errs != nil || summaries != nil {
				t.Errorf("ValidateAllBatchSummaries = (%v, %v, %v), want (nil, nil, nil)", summaries, errs, err)
			}
			if summaries, errs, err := ValidateBatchedArtifacts(tc.m, bundle.Index, dir); err != nil || errs != nil || summaries != nil {
				t.Errorf("ValidateBatchedArtifacts = (%v, %v, %v), want (nil, nil, nil)", summaries, errs, err)
			}
		})
	}
}
