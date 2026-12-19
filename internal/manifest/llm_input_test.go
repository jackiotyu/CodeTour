package manifest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/codetour/codetour/internal/schema"
)

func makeTestManifest(chunks ...Chunk) Manifest {
	return Manifest{
		SchemaVersion: SchemaVersion,
		Repository: RepositoryInfo{
			Scope:     "worktree",
			Languages: []string{"go"},
		},
		Stats: Stats{
			FilesTotal:  len(chunks),
			ChunksTotal: len(chunks),
		},
		Chunks: chunks,
	}
}

func makeChunk(id, path, code string) Chunk {
	return Chunk{
		ID:            id,
		Path:          path,
		Language:      "go",
		Kind:          "function",
		Symbol:        "Fn_" + id,
		ChangeType:    "modified",
		MappingStatus: MappingExact,
		DiffHunks: []DiffHunk{
			{
				OldStart: 1,
				OldCount: 1,
				NewStart: 1,
				NewCount: 1,
				Lines: []DiffLine{
					{Type: "added", NewLine: 1, Code: code},
				},
			},
		},
	}
}

func TestBuildLLMInputSingleMode(t *testing.T) {
	m := makeTestManifest(
		makeChunk("c_0001", "a.go", "return 1"),
		makeChunk("c_0002", "b.go", "return 2"),
	)
	bundle := BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 10000})

	if bundle.Index.Mode != LLMModeSingle {
		t.Fatalf("expected mode %q, got %q", LLMModeSingle, bundle.Index.Mode)
	}
	if bundle.Index.Batching.TotalBatches != 1 {
		t.Fatalf("expected 1 batch, got %d", bundle.Index.Batching.TotalBatches)
	}
	if len(bundle.Index.Chunks) != 2 {
		t.Fatalf("expected 2 inline chunks, got %d", len(bundle.Index.Chunks))
	}
	if len(bundle.Index.ChunkIndex) != 0 {
		t.Fatalf("expected empty chunk_index in single mode, got %d", len(bundle.Index.ChunkIndex))
	}
	if len(bundle.Batches) != 0 {
		t.Fatalf("expected no separate batch files in single mode, got %d", len(bundle.Batches))
	}
	if err := ValidateBatchAllocation(m, bundle); err != nil {
		t.Fatalf("ValidateBatchAllocation failed: %v", err)
	}

	raw, err := json.Marshal(bundle.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateLLMInput(raw); err != nil {
		t.Fatalf("single-mode schema validation failed: %v", err)
	}
}

func TestBuildLLMInputBatchedByCountAndExcludesExcerptsFromIndex(t *testing.T) {
	sentinel := "UNIQUE_SOURCE_EXCERPT_TOKEN_DO_NOT_DUPLICATE"
	chunks := make([]Chunk, 0, 5)
	for i := 1; i <= 5; i++ {
		chunks = append(chunks, makeChunk(
			fmt.Sprintf("c_%04d", i),
			fmt.Sprintf("file_%d.go", i),
			fmt.Sprintf("%s_%d", sentinel, i),
		))
	}
	m := makeTestManifest(chunks...)

	bundle := BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000})
	if bundle.Index.Mode != LLMModeBatched {
		t.Fatalf("expected mode %q, got %q", LLMModeBatched, bundle.Index.Mode)
	}
	if bundle.Index.Batching.TotalBatches != 3 {
		t.Fatalf("expected 3 batches, got %d", bundle.Index.Batching.TotalBatches)
	}
	if err := ValidateBatchAllocation(m, bundle); err != nil {
		t.Fatalf("ValidateBatchAllocation failed: %v", err)
	}

	rawIndex, err := json.Marshal(bundle.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateLLMInput(rawIndex); err != nil {
		t.Fatalf("batched-mode index schema validation failed: %v", err)
	}

	indexStr := string(rawIndex)
	for _, forbidden := range []string{`"chunks"`, `"diff_excerpt"`, sentinel} {
		if strings.Contains(indexStr, forbidden) {
			t.Fatalf("batched global index must not contain %s", forbidden)
		}
	}

	for _, bf := range bundle.Batches {
		bb, err := json.Marshal(bf)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.ValidateLLMBatch(bb); err != nil {
			t.Fatalf("batch %d schema validation failed: %v", bf.BatchIndex, err)
		}
	}

	// Schema must reject batched llm-input if someone injects full "chunks".
	injected := bundle.Index
	injected.Chunks = bundle.Batches[0].Chunks
	injectedRaw, err := json.Marshal(injected)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateLLMInput(injectedRaw); err == nil {
		t.Fatal("expected schema to reject batched llm-input containing chunks")
	}
}

func TestBuildLLMInputBatchedByCharBudget(t *testing.T) {
	c1 := makeChunk("c_0001", "a.go", strings.Repeat("a", 250))
	c2 := makeChunk("c_0002", "b.go", strings.Repeat("b", 250))
	c3 := makeChunk("c_0003", "c.go", strings.Repeat("c", 250))
	m := makeTestManifest(c1, c2, c3)

	// Large chunk count limit, small char limit -> must still split into multiple batches.
	bundle := BuildLLMInput(m, LLMInputOptions{
		BatchSize:     25,
		MaxBatchChars: 600,
	})
	if bundle.Index.Mode != LLMModeBatched {
		t.Fatalf("expected batched mode when char budget exceeded, got %q", bundle.Index.Mode)
	}
	if bundle.Index.Batching.TotalBatches != 3 {
		t.Fatalf("expected 3 batches under char budget, got %d", bundle.Index.Batching.TotalBatches)
	}
	if err := ValidateBatchAllocation(m, bundle); err != nil {
		t.Fatalf("ValidateBatchAllocation failed: %v", err)
	}
}

func TestValidateBatchAllocationCatchesDuplicatesAndOmissions(t *testing.T) {
	m := makeTestManifest(
		makeChunk("c_0001", "a.go", "1"),
		makeChunk("c_0002", "b.go", "2"),
		makeChunk("c_0003", "c.go", "3"),
	)
	bundle := BuildLLMInput(m, LLMInputOptions{BatchSize: 2})

	// Inject duplicate chunk ID in batch 2.
	dup := bundle
	dup.Index.Batching.Batches = append([]LLMBatch(nil), bundle.Index.Batching.Batches...)
	dup.Index.Batching.Batches[1].ChunkIDs = []string{"c_0001", "c_0003"}
	dup.Index.Batching.Batches[1].ChunkCount = 2
	if err := ValidateBatchAllocation(m, dup); err == nil || !strings.Contains(err.Error(), "multiple batches") {
		t.Fatalf("expected duplicate error, got %v", err)
	}

	// Omit a chunk ID from batch 2.
	omit := BuildLLMInput(m, LLMInputOptions{BatchSize: 2})
	omit.Index.Batching.Batches[1].ChunkIDs = []string{"c_0002"}
	omit.Index.Batching.Batches[1].ChunkCount = 1
	if err := ValidateBatchAllocation(m, omit); err == nil {
		t.Fatal("expected error for missing/duplicate chunk allocation")
	}
}

func TestOversizedChunkAndUTF8LineTruncation(t *testing.T) {
	lines := make([]DiffLine, 0, 120)
	for i := 1; i <= 120; i++ {
		lines = append(lines, DiffLine{
			Type: "added",
			NewLine: i,
			Code: fmt.Sprintf("line_%03d_%s", i, strings.Repeat("x", 30)),
		})
	}
	longASCII := makeChunk("c_0001", "minified.js", strings.Repeat("z", 1200))
	longCJK := makeChunk("c_0002", "notes.go", "// "+strings.Repeat("中文测试内容", 150))
	multiLine := Chunk{
		ID:            "c_0003",
		Path:          "big.go",
		Language:      "go",
		Kind:          "function",
		ChangeType:    "modified",
		MappingStatus: MappingExact,
		DiffHunks:     []DiffHunk{{Lines: lines}},
	}
	m := makeTestManifest(longASCII, longCJK, multiLine)

	bundle := BuildLLMInput(m, LLMInputOptions{
		MaxExcerptLines: 20,
		MaxExcerptChars: 500,
		MaxLineChars:    120,
		BatchSize:       10,
		MaxBatchChars:   200, // smaller than a single chunk -> must isolate without dropping or looping
	})
	if bundle.Index.Mode != LLMModeBatched || len(bundle.Batches) != 3 {
		t.Fatalf("expected 3 isolated batches, got mode=%s batches=%d", bundle.Index.Mode, len(bundle.Batches))
	}
	if err := ValidateBatchAllocation(m, bundle); err != nil {
		t.Fatalf("ValidateBatchAllocation failed: %v", err)
	}

	for _, bf := range bundle.Batches {
		ch := bf.Chunks[0]
		if !ch.Truncated {
			t.Fatalf("chunk %s expected Truncated=true", ch.ChunkID)
		}
		if len(ch.DiffExcerpt) > 20 {
			t.Fatalf("chunk %s exceeded max excerpt lines: got %d", ch.ChunkID, len(ch.DiffExcerpt))
		}
		if ch.ExcerptChars > 500 {
			t.Fatalf("chunk %s exceeded max excerpt chars: got %d", ch.ChunkID, ch.ExcerptChars)
		}
		for _, dl := range ch.DiffExcerpt {
			if !utf8.ValidString(dl.Code) {
				t.Fatalf("chunk %s produced invalid UTF-8 string", ch.ChunkID)
			}
		}
	}
}
