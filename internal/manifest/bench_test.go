package manifest

import (
	"fmt"
	"strings"
	"testing"
)

func makeLargeManifestForBench(numChunks int) Manifest {
	chunks := make([]Chunk, 0, numChunks)
	for i := range numChunks {
		lines := make([]DiffLine, 0, 20)
		for ln := 1; ln <= 20; ln++ {
			lines = append(lines, DiffLine{
				Type:    "added",
				NewLine: ln,
				Code:    fmt.Sprintf("const v%d = %q; // %s", ln, "val", strings.Repeat("x", 24)),
			})
		}
		chunks = append(chunks, Chunk{
			ID:            fmt.Sprintf("c_%04d", i+1),
			Path:          fmt.Sprintf("src/file_%03d.ts", i/5),
			Language:      "typescript",
			Kind:          "function",
			Symbol:        fmt.Sprintf("fn%d", i+1),
			ChangeType:    "modified",
			MappingStatus: MappingExact,
			Location: ChunkLocation{
				New: &SourceLocation{Path: fmt.Sprintf("src/file_%03d.ts", i/5), StartLine: 1, EndLine: 20},
			},
			DiffHunks: []DiffHunk{{NewStart: 1, NewCount: 20, Lines: lines}},
		})
	}
	return Manifest{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Repository:    RepositoryInfo{Scope: "worktree", Languages: []string{"typescript"}},
		Stats: Stats{
			FilesTotal:  numChunks / 5,
			ChunksTotal: numChunks,
			ExactChunks: numChunks,
		},
		Chunks: chunks,
	}
}

func BenchmarkBuildAndValidateLLMInputLarge(b *testing.B) {
	m := makeLargeManifestForBench(500)
	opts := LLMInputOptions{BatchSize: 25, MaxBatchChars: 24000}
	b.ResetTimer()
	for range b.N {
		bundle := BuildLLMInput(m, opts)
		if err := ValidateBatchAllocation(m, bundle); err != nil {
			b.Fatal(err)
		}
	}
}
