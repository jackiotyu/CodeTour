package tour

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func BenchmarkValidateBatchedArtifactsLarge(b *testing.B) {
	chunks := make([]manifest.Chunk, 0, 500)
	for i := range 500 {
		lines := make([]manifest.DiffLine, 0, 10)
		for ln := 1; ln <= 10; ln++ {
			lines = append(lines, manifest.DiffLine{
				Type:    "added",
				NewLine: ln,
				Code:    fmt.Sprintf("val_%d := %q", ln, strings.Repeat("a", 20)),
			})
		}
		chunks = append(chunks, manifest.Chunk{
			ID:            fmt.Sprintf("c_%04d", i+1),
			Path:          fmt.Sprintf("pkg/f_%03d.go", i/5),
			Language:      "go",
			Kind:          "function",
			Symbol:        fmt.Sprintf("Fn%d", i+1),
			ChangeType:    "modified",
			MappingStatus: manifest.MappingExact,
			Location: manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: fmt.Sprintf("pkg/f_%03d.go", i/5), StartLine: 1, EndLine: 10},
			},
			DiffHunks: []manifest.DiffHunk{{NewStart: 1, NewCount: 10, Lines: lines}},
		})
	}
	m := manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Repository:    manifest.RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
		Stats:         manifest.Stats{FilesTotal: 100, ChunksTotal: 500, ExactChunks: 500},
		Chunks:        chunks,
	}
	bundle := manifest.BuildLLMInput(m, manifest.LLMInputOptions{BatchSize: 25, MaxBatchChars: 100000})

	dir := b.TempDir()
	for i, bf := range bundle.Batches {
		meta := bundle.Index.Batching.Batches[i]
		bfBytes, err := json.Marshal(bf)
		if err != nil {
			b.Fatal(err)
		}
		p := filepath.Join(dir, filepath.FromSlash(meta.File))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, bfBytes, 0o644); err != nil {
			b.Fatal(err)
		}

		sChunks := make([]BatchChunkSummary, 0, len(meta.ChunkIDs))
		for _, id := range meta.ChunkIDs {
			sChunks = append(sChunks, BatchChunkSummary{
				ChunkID:               id,
				ChangeIntent:          "update logic",
				BehaviorChange:        "minor change",
				PotentialRisks:        []BatchChunkRisk{},
				ReviewFocus:           []string{"check bounds"},
				RelatedChunksInferred: []InferredLink{},
				Uncertainties:         []string{},
			})
		}
		s := BatchSummary{
			SchemaVersion: manifest.SchemaVersion,
			BatchIndex:    meta.BatchIndex,
			TotalBatches:  bundle.Index.Batching.TotalBatches,
			Status:        BatchStatusCompleted,
			Chunks:        sChunks,
		}
		sBytes, err := json.Marshal(s)
		if err != nil {
			b.Fatal(err)
		}
		sp := filepath.Join(dir, filepath.FromSlash(meta.SummaryFile))
		if err := os.MkdirAll(filepath.Dir(sp), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(sp, sBytes, 0o644); err != nil {
			b.Fatal(err)
		}
	}

	b.ResetTimer()
	for range b.N {
		summaries, errs, err := ValidateBatchedArtifacts(m, bundle.Index, dir)
		if err != nil {
			b.Fatalf("unexpected error: %v (%v)", err, errs)
		}
		if len(summaries) != len(bundle.Batches) {
			b.Fatalf("expected %d summaries, got %d", len(bundle.Batches), len(summaries))
		}
	}
}
