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

func makeBoundarySummary() BatchSummary {
	risks := make([]BatchChunkRisk, MaxChunkPotentialRisks)
	for i := range risks {
		risks[i] = BatchChunkRisk{
			Severity:       "medium",
			Category:       "correctness",
			Summary:        strings.Repeat("风", MaxRiskSummaryChars),
			SuggestedCheck: strings.Repeat("查", MaxRiskSuggestedCheckChars),
			Confidence:     "medium",
		}
	}
	focus := make([]string, MaxChunkReviewFocusItems)
	for i := range focus {
		focus[i] = strings.Repeat("点", MaxReviewFocusItemChars)
	}
	links := make([]InferredLink, MaxChunkRelatedLinks)
	for i := range links {
		links[i] = InferredLink{
			TargetHint: strings.Repeat("目", MaxRelatedTargetHintChars),
			Relation:   strings.Repeat("关", MaxRelatedRelationChars),
			Basis:      InferredBasis,
			Confidence: "low",
		}
	}
	uncertainties := make([]string, MaxChunkUncertainties)
	for i := range uncertainties {
		uncertainties[i] = strings.Repeat("疑", MaxUncertaintyItemChars)
	}
	return BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    1,
		TotalBatches:  2,
		Status:        BatchStatusCompleted,
		BatchNotes:    strings.Repeat("注", MaxBatchNotesChars),
		Chunks: []BatchChunkSummary{
			{
				ChunkID:               "c_0001",
				ChangeIntent:          strings.Repeat("意", MaxChunkChangeIntentChars),
				BehaviorChange:        strings.Repeat("变", MaxChunkBehaviorChangeChars),
				PotentialRisks:        risks,
				ReviewFocus:           focus,
				RelatedChunksInferred: links,
				Uncertainties:         uncertainties,
			},
		},
	}
}

func TestBatchSummarySizeLimitsParity(t *testing.T) {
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

	// Failed summary with exact MaxBatchSummaryErrorChars passes schema and limit check.
	failedBoundary := BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    1,
		TotalBatches:  2,
		Status:        BatchStatusFailed,
		Error:         strings.Repeat("错", MaxBatchSummaryErrorChars),
		Chunks:        []BatchChunkSummary{},
	}
	failedData, err := json.Marshal(failedBoundary)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateBatchSummary(failedData); err != nil {
		t.Fatalf("failed boundary summary failed schema validation: %v", err)
	}
	if limErrs := validateBatchSummaryLimits(1, failedBoundary); len(limErrs) != 0 {
		t.Fatalf("failed boundary summary failed validateBatchSummaryLimits: %v", limErrs)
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
				s.Error = strings.Repeat("错", MaxBatchSummaryErrorChars+1)
				s.Chunks = []BatchChunkSummary{}
			},
			wantSub: "error exceeds",
		},
		{
			name: "batch_notes exceeds limit",
			mutate: func(s *BatchSummary) {
				s.BatchNotes = strings.Repeat("注", MaxBatchNotesChars+1)
			},
			wantSub: "batch_notes exceeds",
		},
		{
			name: "change_intent exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].ChangeIntent = strings.Repeat("意", MaxChunkChangeIntentChars+1)
			},
			wantSub: "change_intent exceeds",
		},
		{
			name: "behavior_change exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].BehaviorChange = strings.Repeat("变", MaxChunkBehaviorChangeChars+1)
			},
			wantSub: "behavior_change exceeds",
		},
		{
			name: "potential_risks count exceeds limit",
			mutate: func(s *BatchSummary) {
				extra := s.Chunks[0].PotentialRisks[0]
				s.Chunks[0].PotentialRisks = append(s.Chunks[0].PotentialRisks, extra)
			},
			wantSub: "potential_risks exceeds",
		},
		{
			name: "risk summary exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].PotentialRisks[0].Summary = strings.Repeat("风", MaxRiskSummaryChars+1)
			},
			wantSub: "potential_risks[0].summary exceeds",
		},
		{
			name: "risk suggested_check exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].PotentialRisks[0].SuggestedCheck = strings.Repeat("查", MaxRiskSuggestedCheckChars+1)
			},
			wantSub: "potential_risks[0].suggested_check exceeds",
		},
		{
			name: "review_focus count exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].ReviewFocus = append(s.Chunks[0].ReviewFocus, "x")
			},
			wantSub: "review_focus exceeds",
		},
		{
			name: "review_focus item exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].ReviewFocus[0] = strings.Repeat("点", MaxReviewFocusItemChars+1)
			},
			wantSub: "review_focus[0] exceeds",
		},
		{
			name: "related_chunks_inferred count exceeds limit",
			mutate: func(s *BatchSummary) {
				extra := s.Chunks[0].RelatedChunksInferred[0]
				s.Chunks[0].RelatedChunksInferred = append(s.Chunks[0].RelatedChunksInferred, extra)
			},
			wantSub: "related_chunks_inferred exceeds",
		},
		{
			name: "related target_hint exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].RelatedChunksInferred[0].TargetHint = strings.Repeat("目", MaxRelatedTargetHintChars+1)
			},
			wantSub: "related_chunks_inferred[0].target_hint exceeds",
		},
		{
			name: "related relation exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].RelatedChunksInferred[0].Relation = strings.Repeat("关", MaxRelatedRelationChars+1)
			},
			wantSub: "related_chunks_inferred[0].relation exceeds",
		},
		{
			name: "uncertainties count exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].Uncertainties = append(s.Chunks[0].Uncertainties, "x")
			},
			wantSub: "uncertainties exceeds",
		},
		{
			name: "uncertainties item exceeds limit",
			mutate: func(s *BatchSummary) {
				s.Chunks[0].Uncertainties[0] = strings.Repeat("疑", MaxUncertaintyItemChars+1)
			},
			wantSub: "uncertainties[0] exceeds",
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
			if err := schema.ValidateBatchSummary(raw); err == nil {
				t.Errorf("schema.ValidateBatchSummary unexpectedly passed for %q", tc.name)
			}
			limErrs := validateBatchSummaryLimits(1, s)
			if len(limErrs) == 0 || !strings.Contains(strings.Join(limErrs, " | "), tc.wantSub) {
				t.Errorf("validateBatchSummaryLimits expected error containing %q, got %v", tc.wantSub, limErrs)
			}
			_, errs, err := ValidateBatchSummary(m, b1, 2, raw)
			if err == nil {
				t.Errorf("ValidateBatchSummary unexpectedly passed for %q", tc.name)
			}
			if !strings.Contains(strings.Join(errs, " | "), tc.wantSub) {
				t.Errorf("ValidateBatchSummary expected error containing %q, got %v", tc.wantSub, errs)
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
}
