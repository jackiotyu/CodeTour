package tour

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func TestPropertyTourValidateBijectionAndDuplicateQuestionID(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261220, 6))
	for iter := range 150 {
		n := 1 + rng.IntN(20)
		chunks := make([]manifest.Chunk, n)
		ids := make([]string, n)
		for i := range n {
			id := fmt.Sprintf("c_%04d", i+1)
			chunks[i] = manifest.Chunk{ID: id}
			ids[i] = id
		}
		m := manifest.Manifest{Chunks: chunks}

		// Valid partition into 1..3 sections.
		rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
		k := min(1+rng.IntN(3), n)
		sections := make([]Section, 0, k)
		for s := range k {
			start := (s * n) / k
			end := ((s + 1) * n) / k
			if end > start {
				sections = append(sections, Section{
					ID:         fmt.Sprintf("s_%03d", s+1),
					Title:      "Sec",
					Summary:    "Sum",
					ChunkIDs:   ids[start:end],
					Confidence: "high",
				})
			}
		}
		valid := Tour{
			SchemaVersion: "1.0",
			Overview:      "ok",
			Sections:      sections,
			Risks: []Risk{{
				ID: "r_001", Severity: "low", Category: "other",
				Title: "R", Description: "D", ChunkIDs: []string{ids[0]},
				SuggestedCheck: "check", Confidence: "low",
			}},
			Questions: []Question{{ID: "q_001", Question: "Q1?", ChunkIDs: []string{ids[0]}}},
		}
		raw, err := json.Marshal(valid)
		if err != nil {
			t.Fatal(err)
		}
		if _, errs, err := Validate(m, raw); err != nil {
			t.Fatalf("iter %d: valid tour rejected: %v (%v)", iter, err, errs)
		}

		// Duplicate question_id must be rejected.
		dupQ := valid
		dupQ.Questions = append(dupQ.Questions, Question{ID: "q_001", Question: "Q2?"})
		rawDupQ, _ := json.Marshal(dupQ)
		if _, _, err := Validate(m, rawDupQ); err == nil {
			t.Fatalf("iter %d: duplicate question_id accepted", iter)
		}
	}
}

func TestPropertyBatchedArtifactsRoundTripAndTamperRejection(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261220, 7))
	for iter := range 30 {
		n := 2 + rng.IntN(18)
		chunks := make([]manifest.Chunk, n)
		for i := range n {
			chunks[i] = manifest.Chunk{
				ID:            fmt.Sprintf("c_%04d", i+1),
				Path:          fmt.Sprintf("pkg/f_%02d.go", i),
				Language:      "go",
				Kind:          "function",
				Symbol:        fmt.Sprintf("Fn%d", i+1),
				ChangeType:    "modified",
				MappingStatus: manifest.MappingExact,
				DiffHunks:     []manifest.DiffHunk{{NewStart: 1, NewCount: 1, Lines: []manifest.DiffLine{{Type: "added", NewLine: 1, Code: "x := 1"}}}},
			}
		}
		m := manifest.Manifest{
			SchemaVersion: manifest.SchemaVersion,
			GeneratedAt:   "2026-01-01T00:00:00Z",
			Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
			Stats:         manifest.Stats{FilesTotal: n, ChunksTotal: n, ExactChunks: n},
			Chunks:        chunks,
		}
		bundle := manifest.BuildLLMInput(m, manifest.LLMInputOptions{BatchSize: max(1, n/3), MaxBatchChars: 10000})
		if bundle.Index.Mode != manifest.LLMModeBatched {
			continue
		}

		dir := t.TempDir()
		for i, bf := range bundle.Batches {
			meta := bundle.Index.Batching.Batches[i]
			p := filepath.Join(dir, filepath.FromSlash(meta.File))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			bb, _ := json.Marshal(bf)
			if err := os.WriteFile(p, bb, 0o644); err != nil {
				t.Fatal(err)
			}
			sChunks := make([]BatchChunkSummary, len(meta.ChunkIDs))
			for j, id := range meta.ChunkIDs {
				sChunks[j] = BatchChunkSummary{
					ChunkID: id, ChangeIntent: "i", BehaviorChange: "b",
					PotentialRisks: []BatchChunkRisk{}, ReviewFocus: []string{"f"},
					RelatedChunksInferred: []InferredLink{}, Uncertainties: []string{},
				}
			}
			s := BatchSummary{
				SchemaVersion: manifest.SchemaVersion, BatchIndex: meta.BatchIndex,
				TotalBatches: bundle.Index.Batching.TotalBatches, Status: BatchStatusCompleted, Chunks: sChunks,
			}
			sp := filepath.Join(dir, filepath.FromSlash(meta.SummaryFile))
			_ = os.MkdirAll(filepath.Dir(sp), 0o755)
			sb, _ := json.Marshal(s)
			if err := os.WriteFile(sp, sb, 0o644); err != nil {
				t.Fatal(err)
			}
		}

		summaries, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err != nil || len(summaries) != len(bundle.Batches) {
			t.Fatalf("iter %d: valid batched artifacts rejected: err=%v errs=%v", iter, err, errs)
		}

		// Tamper one random batch summary to status="failed" -> must fail fast.
		badIdx := rng.IntN(len(bundle.Batches))
		meta := bundle.Index.Batching.Batches[badIdx]
		bad := BatchSummary{
			SchemaVersion: manifest.SchemaVersion, BatchIndex: meta.BatchIndex,
			TotalBatches: bundle.Index.Batching.TotalBatches, Status: BatchStatusFailed, Error: "timeout", Chunks: []BatchChunkSummary{},
		}
		sb, _ := json.Marshal(bad)
		_ = os.WriteFile(filepath.Join(dir, filepath.FromSlash(meta.SummaryFile)), sb, 0o644)
		if _, _, err := ValidateBatchedArtifacts(m, bundle.Index, dir); err == nil {
			t.Fatalf("iter %d: failed batch %d was accepted", iter, meta.BatchIndex)
		}
	}
}
