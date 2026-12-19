package manifest

import (
	"encoding/json"
	"fmt"
	"slices"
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
	dup.Index.Batching.Batches = slices.Clone(bundle.Index.Batching.Batches)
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
			Type:    "added",
			NewLine: i,
			Code:    fmt.Sprintf("line_%03d_%s", i, strings.Repeat("x", 30)),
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

func TestValidateArtifactRelPath(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "simple relative", input: "batches/batch_001.json", want: "batches/batch_001.json"},
		{name: "leading dot slash", input: "./sub/file.json", want: "sub/file.json"},
		{name: "single filename", input: "file.json", want: "file.json"},
		{name: "empty", input: "", wantErr: true},
		{name: "dot", input: ".", wantErr: true},
		{name: "parent traversal", input: "../a.json", wantErr: true},
		{name: "parent dir only", input: "../", wantErr: true},
		{name: "inner dotdot", input: "a/../b", wantErr: true},
		{name: "trailing dotdot", input: "a/..", wantErr: true},
		{name: "abs unix", input: "/abs/file.json", wantErr: true},
		{name: "backslash traversal", input: `..\win`, wantErr: true},
		{name: "backslash subdir", input: `a\b`, wantErr: true},
		{name: "windows drive backslash", input: `C:\x`, wantErr: true},
		{name: "windows drive slash", input: "C:/x", wantErr: true},
		{name: "windows drive relative", input: "C:x", wantErr: true},
		{name: "lowercase windows drive slash", input: "d:/x", wantErr: true},
		{name: "lowercase windows drive relative", input: "d:x", wantErr: true},
		{name: "windows unc", input: `\\server\share\x`, wantErr: true},
		{name: "unc forward slash", input: "//server/share/x", wantErr: true},
		{name: "mixed dot dot", input: "./../a.json", wantErr: true},
		{name: "trailing slash dir", input: "batches/", wantErr: true},
		{name: "trailing slash file", input: "batches/batch_001.json/", wantErr: true},
		{name: "nul byte", input: "batches/a\x00b.json", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateArtifactRelPath(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ValidateArtifactRelPath(%q) expected error, got %q", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateArtifactRelPath(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("ValidateArtifactRelPath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestValidateLLMInputAgainstManifest(t *testing.T) {
	t.Run("valid zero-chunk single mode", func(t *testing.T) {
		m := makeTestManifest()
		bundle := BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 10000})
		if err := ValidateLLMInputAgainstManifest(m, bundle.Index); err != nil {
			t.Fatalf("expected valid 0-chunk single mode, got %v", err)
		}
		if err := ValidateBatchAllocation(m, bundle); err != nil {
			t.Fatalf("ValidateBatchAllocation failed: %v", err)
		}
	})

	t.Run("valid single mode", func(t *testing.T) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
		)
		bundle := BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 10000})
		if err := ValidateLLMInputAgainstManifest(m, bundle.Index); err != nil {
			t.Fatalf("expected valid single mode, got %v", err)
		}
	})

	t.Run("valid batched mode", func(t *testing.T) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "1"),
			makeChunk("c_0002", "b.go", "2"),
			makeChunk("c_0003", "c.go", "3"),
		)
		bundle := BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000})
		if err := ValidateLLMInputAgainstManifest(m, bundle.Index); err != nil {
			t.Fatalf("expected valid batched mode, got %v", err)
		}
	})

	makeSingle := func() (Manifest, LLMInput) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "1"),
			makeChunk("c_0002", "b.go", "2"),
		)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 10000}).Index
	}

	makeBatched := func() (Manifest, LLMInput) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "1"),
			makeChunk("c_0002", "b.go", "2"),
			makeChunk("c_0003", "c.go", "3"),
		)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000}).Index
	}

	cases := []struct {
		name    string
		build   func() (Manifest, LLMInput)
		wantErr string
	}{
		{
			name: "stats.chunks_total mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Stats.ChunksTotal = 99
				return m, idx
			},
			wantErr: "stats.chunks_total",
		},
		{
			name: "duplicate chunk id within batch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].ChunkIDs = []string{"c_0001", "c_0001"}
				idx.Batching.Batches[0].ChunkCount = 2
				return m, idx
			},
			wantErr: "multiple batches",
		},
		{
			name: "duplicate chunk id across batches",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].ChunkIDs = []string{"c_0001", "c_0003"}
				idx.Batching.Batches[1].ChunkCount = 2
				return m, idx
			},
			wantErr: "multiple batches",
		},
		{
			name: "duplicate chunk id in chunk_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.ChunkIndex[2].ChunkID = "c_0001"
				idx.ChunkIndex[2].BatchIndex = 1
				return m, idx
			},
			wantErr: "duplicate chunk_id",
		},
		{
			name: "duplicate chunk id in single mode inline chunks",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Chunks[1].ChunkID = "c_0001"
				return m, idx
			},
			wantErr: "duplicate chunk_id",
		},
		{
			name: "unknown chunk id in batch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].ChunkIDs = []string{"c_0001", "c_9999"}
				return m, idx
			},
			wantErr: "unknown chunk_id",
		},
		{
			name: "unknown chunk id in chunk_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.ChunkIndex[0].ChunkID = "c_9999"
				return m, idx
			},
			wantErr: "unknown chunk_id",
		},
		{
			name: "unknown chunk id in single mode inline chunks",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Chunks[0].ChunkID = "c_9999"
				return m, idx
			},
			wantErr: "unknown chunk_id",
		},
		{
			name: "missing chunk id in batch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].ChunkIDs = []string{}
				idx.Batching.Batches[1].ChunkCount = 0
				return m, idx
			},
			wantErr: "chunk_count must be >= 1",
		},
		{
			name: "missing chunk id from batches non-empty",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].ChunkIDs = []string{"c_0001"}
				idx.Batching.Batches[0].ChunkCount = 1
				return m, idx
			},
			wantErr: "missing from batches",
		},
		{
			name: "missing chunk id in chunk_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.ChunkIndex = idx.ChunkIndex[:2]
				return m, idx
			},
			wantErr: "chunk_index length",
		},
		{
			name: "missing chunk id in single mode inline chunks",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Chunks = idx.Chunks[:1]
				return m, idx
			},
			wantErr: "inline chunks length",
		},
		{
			name: "chunk_count mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].ChunkCount = 5
				return m, idx
			},
			wantErr: "chunk_count (5)",
		},
		{
			name: "non-contiguous batch_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].BatchIndex = 3
				return m, idx
			},
			wantErr: "unexpected batch_index 3",
		},
		{
			name: "duplicate batch_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].BatchIndex = 1
				return m, idx
			},
			wantErr: "unexpected batch_index 1",
		},
		{
			name: "total_batches mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.TotalBatches = 5
				return m, idx
			},
			wantErr: "total_batches",
		},
		{
			name: "chunk_index batch_index mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.ChunkIndex[0].BatchIndex = 2
				return m, idx
			},
			wantErr: "disagrees with batch allocation",
		},
		{
			name: "single mode with residual file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].File = "batches/batch_001.json"
				return m, idx
			},
			wantErr: "must not set file or summary_file",
		},
		{
			name: "single mode with residual summary_file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].SummaryFile = "batch-summaries/batch_001.summary.json"
				return m, idx
			},
			wantErr: "must not set file or summary_file",
		},
		{
			name: "single mode with chunk_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.ChunkIndex = []LLMChunkIndexEntry{{ChunkID: "c_0001", BatchIndex: 1}}
				return m, idx
			},
			wantErr: "must not populate chunk_index",
		},
		{
			name: "single mode with total_batches > 1",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Mode = LLMModeSingle
				idx.ChunkIndex = nil
				return m, idx
			},
			wantErr: "total_batches 1",
		},
		{
			name: "batched mode missing chunk_index",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.ChunkIndex = nil
				return m, idx
			},
			wantErr: "chunk_index length",
		},
		{
			name: "batched mode embedding chunks",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Chunks = []LLMChunk{{ChunkID: "c_0001"}}
				return m, idx
			},
			wantErr: "must not contain full chunks",
		},
		{
			name: "batched mode missing file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[0].File = ""
				return m, idx
			},
			wantErr: "invalid file path",
		},
		{
			name: "batched mode missing summary_file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[0].SummaryFile = ""
				return m, idx
			},
			wantErr: "invalid summary_file path",
		},
		{
			name: "batched mode duplicate file across batches",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].File = idx.Batching.Batches[0].File
				return m, idx
			},
			wantErr: "duplicate artifact path",
		},
		{
			name: "batched mode duplicate summary_file across batches",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].SummaryFile = idx.Batching.Batches[0].SummaryFile
				return m, idx
			},
			wantErr: "duplicate artifact path",
		},
		{
			name: "batched mode file equals summary_file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[0].SummaryFile = idx.Batching.Batches[0].File
				return m, idx
			},
			wantErr: "must differ",
		},
		{
			name: "batched mode path traversal in file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[0].File = "../escape.json"
				return m, idx
			},
			wantErr: "invalid file path",
		},
		{
			name: "batched mode path traversal in summary_file",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[0].SummaryFile = "batch-summaries/../escape.json"
				return m, idx
			},
			wantErr: "invalid summary_file path",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, idx := tc.build()
			err := ValidateLLMInputAgainstManifest(m, idx)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestSingleModeChunkContentTamperingAndOrderMismatch(t *testing.T) {
	makeSingle := func() (Manifest, LLMInput) {
		c1 := makeChunk("c_0001", "a.go", "return 1")
		c1.OldPath = "old_a.go"
		c2 := makeChunk("c_0002", "b.go", "return 2")
		m := makeTestManifest(c1, c2)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 10000}).Index
	}

	cases := []struct {
		name      string
		tamper    func(*LLMChunk)
		wantField string
	}{
		{name: "path", tamper: func(c *LLMChunk) { c.Path = "evil.go" }, wantField: "path"},
		{name: "old_path", tamper: func(c *LLMChunk) { c.OldPath = "evil_old.go" }, wantField: "old_path"},
		{name: "symbol", tamper: func(c *LLMChunk) { c.Symbol = "TamperedFn" }, wantField: "symbol"},
		{name: "language", tamper: func(c *LLMChunk) { c.Language = "python" }, wantField: "language"},
		{name: "kind", tamper: func(c *LLMChunk) { c.Kind = "file" }, wantField: "kind"},
		{name: "change_type", tamper: func(c *LLMChunk) { c.ChangeType = "deleted" }, wantField: "change_type"},
		{name: "mapping_status", tamper: func(c *LLMChunk) { c.MappingStatus = MappingFallback }, wantField: "mapping_status"},
		{name: "is_binary", tamper: func(c *LLMChunk) { c.IsBinary = true }, wantField: "is_binary"},
		{name: "truncated", tamper: func(c *LLMChunk) { c.Truncated = true }, wantField: "truncated"},
		{name: "total_diff_lines", tamper: func(c *LLMChunk) { c.TotalDiffLines = 99 }, wantField: "total_diff_lines"},
		{name: "excerpt_chars", tamper: func(c *LLMChunk) { c.ExcerptChars = 999 }, wantField: "excerpt_chars"},
		{name: "diff_excerpt code modified", tamper: func(c *LLMChunk) { c.DiffExcerpt[0].Code = "return 999" }, wantField: "diff_excerpt"},
		{name: "diff_excerpt line type modified", tamper: func(c *LLMChunk) { c.DiffExcerpt[0].Type = "deleted" }, wantField: "diff_excerpt"},
		{name: "diff_excerpt line removed", tamper: func(c *LLMChunk) { c.DiffExcerpt = nil }, wantField: "diff_excerpt"},
		{name: "diff_excerpt extra line added", tamper: func(c *LLMChunk) {
			c.DiffExcerpt = append(c.DiffExcerpt, LLMDiffLine{Type: "added", Code: "extra"})
		}, wantField: "diff_excerpt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, idx := makeSingle()
			targetID := idx.Chunks[0].ChunkID
			tc.tamper(&idx.Chunks[0])
			err := ValidateLLMInputAgainstManifest(m, idx)
			if err == nil {
				t.Fatalf("expected error for tampered %s, got nil", tc.name)
			}
			msg := err.Error()
			for _, want := range []string{"batch 1", targetID, tc.wantField} {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing expected substring %q", msg, want)
				}
			}
		})
	}

	t.Run("inline chunk order mismatch", func(t *testing.T) {
		m, idx := makeSingle()
		idx.Chunks[0], idx.Chunks[1] = idx.Chunks[1], idx.Chunks[0]
		err := ValidateLLMInputAgainstManifest(m, idx)
		if err == nil {
			t.Fatal("expected error for swapped inline chunk order, got nil")
		}
		if !strings.Contains(err.Error(), "does not match batch chunk_ids") {
			t.Fatalf("unexpected error for swapped inline chunk order: %v", err)
		}
	})
}

func TestBatchedChunkIndexContentTampering(t *testing.T) {
	makeBatched := func() (Manifest, LLMInput) {
		c1 := makeChunk("c_0001", "a.go", "1")
		c1.OldPath = "old_a.go"
		c2 := makeChunk("c_0002", "b.go", "2")
		c3 := makeChunk("c_0003", "c.go", "3")
		m := makeTestManifest(c1, c2, c3)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000}).Index
	}

	cases := []struct {
		name      string
		tamper    func(*LLMChunkIndexEntry)
		wantField string
	}{
		{name: "path", tamper: func(e *LLMChunkIndexEntry) { e.Path = "evil.go" }, wantField: "path"},
		{name: "old_path", tamper: func(e *LLMChunkIndexEntry) { e.OldPath = "evil_old.go" }, wantField: "old_path"},
		{name: "symbol", tamper: func(e *LLMChunkIndexEntry) { e.Symbol = "TamperedFn" }, wantField: "symbol"},
		{name: "language", tamper: func(e *LLMChunkIndexEntry) { e.Language = "rust" }, wantField: "language"},
		{name: "kind", tamper: func(e *LLMChunkIndexEntry) { e.Kind = "file" }, wantField: "kind"},
		{name: "change_type", tamper: func(e *LLMChunkIndexEntry) { e.ChangeType = "added" }, wantField: "change_type"},
		{name: "mapping_status", tamper: func(e *LLMChunkIndexEntry) { e.MappingStatus = MappingFallback }, wantField: "mapping_status"},
		{name: "is_binary", tamper: func(e *LLMChunkIndexEntry) { e.IsBinary = true }, wantField: "is_binary"},
		{name: "truncated", tamper: func(e *LLMChunkIndexEntry) { e.Truncated = true }, wantField: "truncated"},
		{name: "total_diff_lines", tamper: func(e *LLMChunkIndexEntry) { e.TotalDiffLines = 42 }, wantField: "total_diff_lines"},
		{name: "excerpt_chars", tamper: func(e *LLMChunkIndexEntry) { e.ExcerptChars = 420 }, wantField: "excerpt_chars"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, idx := makeBatched()
			entry := &idx.ChunkIndex[2]
			targetID := entry.ChunkID
			wantBatch := fmt.Sprintf("batch %d", entry.BatchIndex)
			tc.tamper(entry)
			err := ValidateLLMInputAgainstManifest(m, idx)
			if err == nil {
				t.Fatalf("expected error for tampered chunk_index %s, got nil", tc.name)
			}
			msg := err.Error()
			for _, want := range []string{wantBatch, targetID, tc.wantField} {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing expected substring %q", msg, want)
				}
			}
		})
	}
}

func TestBatchedFileContentTampering(t *testing.T) {
	makeBatched := func() (Manifest, LLMInputBundle) {
		c1 := makeChunk("c_0001", "a.go", "return 1")
		c1.OldPath = "old_a.go"
		c2 := makeChunk("c_0002", "b.go", "return 2")
		c3 := makeChunk("c_0003", "c.go", "return 3")
		m := makeTestManifest(c1, c2, c3)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000})
	}

	cases := []struct {
		name      string
		tamper    func(*LLMChunk)
		wantField string
	}{
		{name: "path", tamper: func(c *LLMChunk) { c.Path = "evil.go" }, wantField: "path"},
		{name: "old_path", tamper: func(c *LLMChunk) { c.OldPath = "evil_old.go" }, wantField: "old_path"},
		{name: "symbol", tamper: func(c *LLMChunk) { c.Symbol = "TamperedFn" }, wantField: "symbol"},
		{name: "language", tamper: func(c *LLMChunk) { c.Language = "python" }, wantField: "language"},
		{name: "kind", tamper: func(c *LLMChunk) { c.Kind = "file" }, wantField: "kind"},
		{name: "change_type", tamper: func(c *LLMChunk) { c.ChangeType = "deleted" }, wantField: "change_type"},
		{name: "mapping_status", tamper: func(c *LLMChunk) { c.MappingStatus = MappingFallback }, wantField: "mapping_status"},
		{name: "is_binary", tamper: func(c *LLMChunk) { c.IsBinary = true }, wantField: "is_binary"},
		{name: "truncated", tamper: func(c *LLMChunk) { c.Truncated = true }, wantField: "truncated"},
		{name: "total_diff_lines", tamper: func(c *LLMChunk) { c.TotalDiffLines = 99 }, wantField: "total_diff_lines"},
		{name: "excerpt_chars", tamper: func(c *LLMChunk) { c.ExcerptChars = 999 }, wantField: "excerpt_chars"},
		{name: "diff_excerpt code modified", tamper: func(c *LLMChunk) { c.DiffExcerpt[0].Code = "return 999" }, wantField: "diff_excerpt"},
		{name: "diff_excerpt line type modified", tamper: func(c *LLMChunk) { c.DiffExcerpt[0].Type = "deleted" }, wantField: "diff_excerpt"},
		{name: "diff_excerpt length mismatch", tamper: func(c *LLMChunk) { c.DiffExcerpt = nil }, wantField: "diff_excerpt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, bundle := makeBatched()
			batchIdx := 1
			expectedBatch := bundle.Index.Batching.Batches[batchIdx]
			bf := &bundle.Batches[batchIdx]
			targetID := bf.Chunks[0].ChunkID
			wantBatch := fmt.Sprintf("batch %d", expectedBatch.BatchIndex)
			tc.tamper(&bf.Chunks[0])

			if err := ValidateBatchAllocation(m, bundle); err == nil {
				t.Fatalf("ValidateBatchAllocation expected error for tampered %s, got nil", tc.name)
			} else {
				msg := err.Error()
				for _, want := range []string{wantBatch, targetID, tc.wantField} {
					if !strings.Contains(msg, want) {
						t.Fatalf("ValidateBatchAllocation error %q missing expected substring %q", msg, want)
					}
				}
			}

			errs := ValidateBatchFileAgainstManifest(m, bundle.Index, expectedBatch, *bf)
			if len(errs) == 0 {
				t.Fatalf("ValidateBatchFileAgainstManifest expected error for tampered %s, got none", tc.name)
			}
			for _, want := range []string{wantBatch, targetID, tc.wantField} {
				if !strings.Contains(errs[0], want) {
					t.Fatalf("ValidateBatchFileAgainstManifest error %q missing expected substring %q", errs[0], want)
				}
			}
		})
	}
}

func TestCustomMaxLineCharsSchemaRoundTrip(t *testing.T) {
	m := makeTestManifest(
		makeChunk("c_0001", "long.go", strings.Repeat("a", 300)),
		makeChunk("c_0002", "short.go", "return 1"),
	)
	bundle := BuildLLMInput(m, LLMInputOptions{
		MaxLineChars:  120,
		BatchSize:     10,
		MaxBatchChars: 10000,
	})

	if bundle.Index.Batching.MaxLineChars != 120 {
		t.Fatalf("expected MaxLineChars=120, got %d", bundle.Index.Batching.MaxLineChars)
	}
	if !bundle.Index.Chunks[0].Truncated {
		t.Fatal("expected long line chunk to be truncated")
	}

	raw, err := json.Marshal(bundle.Index)
	if err != nil {
		t.Fatalf("marshal bundle.Index failed: %v", err)
	}
	if err := schema.ValidateLLMInput(raw); err != nil {
		t.Fatalf("schema.ValidateLLMInput failed: %v", err)
	}
	if err := ValidateBatchAllocation(m, bundle); err != nil {
		t.Fatalf("ValidateBatchAllocation failed: %v", err)
	}

	var roundTripped LLMInput
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatalf("unmarshal bundle.Index failed: %v", err)
	}
	if roundTripped.Batching.MaxLineChars != 120 {
		t.Fatalf("expected round-tripped MaxLineChars=120, got %d", roundTripped.Batching.MaxLineChars)
	}
	if err := ValidateBatchAllocation(m, LLMInputBundle{Index: roundTripped}); err != nil {
		t.Fatalf("ValidateBatchAllocation on round-tripped index failed: %v", err)
	}
}

func TestBatchFileMetadataTampering(t *testing.T) {
	makeBatched := func() (Manifest, LLMInputBundle) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
			makeChunk("c_0003", "c.go", "return 3"),
		)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000})
	}

	cases := []struct {
		name      string
		tamper    func(*LLMBatchFile)
		wantField string
	}{
		{name: "schema_version", tamper: func(bf *LLMBatchFile) { bf.SchemaVersion = "999.0.0" }, wantField: "schema_version"},
		{name: "task", tamper: func(bf *LLMBatchFile) { bf.Task = "wrong_task" }, wantField: "task"},
		{name: "batch_index", tamper: func(bf *LLMBatchFile) { bf.BatchIndex = 99 }, wantField: "batch_index"},
		{name: "total_batches", tamper: func(bf *LLMBatchFile) { bf.TotalBatches = 99 }, wantField: "total_batches"},
		{name: "summary_file", tamper: func(bf *LLMBatchFile) { bf.SummaryFile = "wrong/summary.json" }, wantField: "summary_file"},
		{name: "chunk_count", tamper: func(bf *LLMBatchFile) { bf.ChunkCount = 99 }, wantField: "chunk_count"},
		{name: "estimated_chars", tamper: func(bf *LLMBatchFile) { bf.EstimatedChars += 1 }, wantField: "estimated_chars"},
		{name: "constraints.allowed_chunk_ids_only", tamper: func(bf *LLMBatchFile) { bf.Constraints.AllowedChunkIDsOnly = false }, wantField: "allowed_chunk_ids_only"},
		{name: "constraints.require_all_chunks", tamper: func(bf *LLMBatchFile) { bf.Constraints.RequireAllChunks = false }, wantField: "require_all_chunks"},
		{name: "constraints.no_line_numbers", tamper: func(bf *LLMBatchFile) { bf.Constraints.NoLineNumbers = false }, wantField: "no_line_numbers"},
		{name: "constraints.no_duplicate_chunks", tamper: func(bf *LLMBatchFile) { bf.Constraints.NoDuplicateChunks = false }, wantField: "no_duplicate_chunks"},
		{name: "constraints.inferred_cross_batch_only", tamper: func(bf *LLMBatchFile) { bf.Constraints.InferredCrossBatchOnly = false }, wantField: "inferred_cross_batch_only"},
		{name: "constraints.fail_on_batch_error", tamper: func(bf *LLMBatchFile) { bf.Constraints.FailOnBatchError = false }, wantField: "fail_on_batch_error"},
		{name: "chunk_ids length mismatch", tamper: func(bf *LLMBatchFile) { bf.ChunkIDs = []string{} }, wantField: "chunk_ids"},
		{name: "chunk_ids element mismatch", tamper: func(bf *LLMBatchFile) { bf.ChunkIDs = []string{"c_9999"} }, wantField: "chunk_ids[0]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, bundle := makeBatched()
			batchIdx := 1
			expectedBatch := bundle.Index.Batching.Batches[batchIdx]
			bf := &bundle.Batches[batchIdx]
			wantBatch := fmt.Sprintf("batch %d", expectedBatch.BatchIndex)
			tc.tamper(bf)

			err := ValidateBatchAllocation(m, bundle)
			if err == nil {
				t.Fatalf("ValidateBatchAllocation expected error for tampered %s, got nil", tc.name)
			}
			for _, want := range []string{wantBatch, tc.wantField} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("ValidateBatchAllocation error %q missing expected substring %q", err.Error(), want)
				}
			}

			errs := ValidateBatchFileAgainstManifest(m, bundle.Index, expectedBatch, *bf)
			if len(errs) == 0 {
				t.Fatalf("ValidateBatchFileAgainstManifest expected error for tampered %s, got none", tc.name)
			}
			for _, want := range []string{wantBatch, tc.wantField} {
				if !strings.Contains(errs[0], want) {
					t.Fatalf("ValidateBatchFileAgainstManifest error %q missing expected substring %q", errs[0], want)
				}
			}
		})
	}
}

func TestLLMInputMetadataTampering(t *testing.T) {
	makeSingle := func() (Manifest, LLMInput) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
		)
		m.Stats.BinaryFiles = 1
		m.Stats.UnsupportedFiles = 2
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 10000}).Index
	}

	makeBatched := func() (Manifest, LLMInput) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
			makeChunk("c_0003", "c.go", "return 3"),
		)
		return m, BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 100000}).Index
	}

	cases := []struct {
		name    string
		build   func() (Manifest, LLMInput)
		wantErr string
	}{
		{
			name: "repository.languages mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Repository.Languages = []string{"go", "python"}
				return m, idx
			},
			wantErr: "repository.languages",
		},
		{
			name: "stats.files_total mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Stats.FilesTotal = 99
				return m, idx
			},
			wantErr: "stats.files_total",
		},
		{
			name: "stats.binary_files mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Stats.BinaryFiles = 99
				return m, idx
			},
			wantErr: "stats.binary_files",
		},
		{
			name: "stats.unsupported_files mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Stats.UnsupportedFiles = 99
				return m, idx
			},
			wantErr: "stats.unsupported_files",
		},
		{
			name: "single mode batch estimated_chars mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeSingle()
				idx.Batching.Batches[0].EstimatedChars += 1
				return m, idx
			},
			wantErr: "batch 1 estimated_chars",
		},
		{
			name: "batched mode batch estimated_chars mismatch",
			build: func() (Manifest, LLMInput) {
				m, idx := makeBatched()
				idx.Batching.Batches[1].EstimatedChars += 1
				return m, idx
			},
			wantErr: "batch 2 estimated_chars",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, idx := tc.build()
			err := ValidateLLMInputAgainstManifest(m, idx)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestUnicodeMultiByteHandling(t *testing.T) {
	cjk := "你好世界测试代码"
	emoji := "🚀🔥✨🎉"
	combining := "cafe\u0301 na\u0069\u0308ve"

	// Build an ASCII line with the exact same rune count as cjk+emoji+combining.
	mixed := cjk + " " + emoji + " " + combining
	mixedRunes := utf8.RuneCountInString(mixed)
	asciiSameRunes := strings.Repeat("a", mixedRunes)

	mMixed := makeTestManifest(makeChunk("c_0001", "unicode.go", mixed))
	mASCII := makeTestManifest(makeChunk("c_0001", "unicode.go", asciiSameRunes))

	bMixed := BuildLLMInput(mMixed, LLMInputOptions{MaxLineChars: 200, BatchSize: 10, MaxBatchChars: 10000})
	bASCII := BuildLLMInput(mASCII, LLMInputOptions{MaxLineChars: 200, BatchSize: 10, MaxBatchChars: 10000})

	chMixed := bMixed.Index.Chunks[0]
	if chMixed.ExcerptChars != mixedRunes {
		t.Fatalf("ExcerptChars = %d, want exact rune count %d", chMixed.ExcerptChars, mixedRunes)
	}
	if bMixed.Index.Batching.Batches[0].EstimatedChars <= bASCII.Index.Batching.Batches[0].EstimatedChars {
		t.Fatalf("expected multi-byte EstimatedChars (%d) > equal-rune ASCII (%d)",
			bMixed.Index.Batching.Batches[0].EstimatedChars,
			bASCII.Index.Batching.Batches[0].EstimatedChars,
		)
	}

	// Verify truncateLine preserves valid UTF-8 and stays within MaxLineChars runes.
	for _, tc := range []struct {
		name     string
		input    string
		maxRunes int
	}{
		{name: "CJK truncated", input: strings.Repeat("中文", 80), maxRunes: 50},
		{name: "emoji truncated", input: strings.Repeat("🚀🔥", 60), maxRunes: 40},
		{name: "combining truncated", input: strings.Repeat("e\u0301", 80), maxRunes: 35},
		{name: "maxRunes smaller than suffix", input: strings.Repeat("🚀🔥", 20), maxRunes: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, cut := truncateLine(tc.input, tc.maxRunes)
			if !cut {
				t.Fatalf("expected truncation for %s", tc.name)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("truncateLine produced invalid UTF-8: %q", got)
			}
			if rc := utf8.RuneCountInString(got); rc > tc.maxRunes {
				t.Fatalf("truncateLine rune count %d exceeds maxRunes %d", rc, tc.maxRunes)
			}
		})
	}

	// Round-trip validation.
	if err := ValidateBatchAllocation(mMixed, bMixed); err != nil {
		t.Fatalf("ValidateBatchAllocation failed: %v", err)
	}
	raw, err := json.Marshal(bMixed.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateLLMInput(raw); err != nil {
		t.Fatalf("schema.ValidateLLMInput failed: %v", err)
	}
	var rt LLMInput
	if err := json.Unmarshal(raw, &rt); err != nil {
		t.Fatal(err)
	}
	if err := ValidateLLMInputAgainstManifest(mMixed, rt); err != nil {
		t.Fatalf("ValidateLLMInputAgainstManifest on round-tripped unicode index failed: %v", err)
	}
}

func TestCustomMaxLineCharsBatchedModeRoundTrip(t *testing.T) {
	m := makeTestManifest(
		makeChunk("c_0001", "cjk.go", "// "+strings.Repeat("中文日志🚀", 60)),
		makeChunk("c_0002", "emoji.go", "// "+strings.Repeat("🔥e\u0301", 70)),
		makeChunk("c_0003", "short.go", "return 1"),
	)
	bundle := BuildLLMInput(m, LLMInputOptions{
		MaxLineChars:  80,
		BatchSize:     2,
		MaxBatchChars: 100000,
	})

	if bundle.Index.Mode != LLMModeBatched {
		t.Fatalf("expected batched mode, got %q", bundle.Index.Mode)
	}
	if bundle.Index.Batching.MaxLineChars != 80 {
		t.Fatalf("expected MaxLineChars=80, got %d", bundle.Index.Batching.MaxLineChars)
	}

	rawIndex, err := json.Marshal(bundle.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateLLMInput(rawIndex); err != nil {
		t.Fatalf("schema.ValidateLLMInput failed: %v", err)
	}
	var rtIndex LLMInput
	if err := json.Unmarshal(rawIndex, &rtIndex); err != nil {
		t.Fatal(err)
	}

	rtBatches := make([]LLMBatchFile, len(bundle.Batches))
	for i, bf := range bundle.Batches {
		rawBatch, err := json.Marshal(bf)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.ValidateLLMBatch(rawBatch); err != nil {
			t.Fatalf("batch %d schema validation failed: %v", bf.BatchIndex, err)
		}
		if err := json.Unmarshal(rawBatch, &rtBatches[i]); err != nil {
			t.Fatal(err)
		}
	}

	rtBundle := LLMInputBundle{Index: rtIndex, Batches: rtBatches}
	if err := ValidateBatchAllocation(m, rtBundle); err != nil {
		t.Fatalf("ValidateBatchAllocation on round-tripped batched bundle failed: %v", err)
	}
	for i, bf := range rtBatches {
		if errs := ValidateBatchFileAgainstManifest(m, rtIndex, rtIndex.Batching.Batches[i], bf); len(errs) > 0 {
			t.Fatalf("ValidateBatchFileAgainstManifest batch %d failed: %v", bf.BatchIndex, errs)
		}
		for _, ch := range bf.Chunks {
			for _, dl := range ch.DiffExcerpt {
				if !utf8.ValidString(dl.Code) {
					t.Fatalf("invalid UTF-8 in batch %d chunk %s", bf.BatchIndex, ch.ChunkID)
				}
				if rc := utf8.RuneCountInString(dl.Code); rc > 80 {
					t.Fatalf("chunk %s line rune count %d exceeds MaxLineChars 80", ch.ChunkID, rc)
				}
			}
		}
	}

	// Tampering MaxLineChars must cause excerpt/metadata mismatch detection.
	tampered := rtIndex
	tampered.Batching.MaxLineChars = 120
	if err := ValidateLLMInputAgainstManifest(m, tampered); err == nil {
		t.Fatal("expected error when MaxLineChars is tampered in batched index")
	}
	if errs := ValidateBatchFileAgainstManifest(m, tampered, tampered.Batching.Batches[0], rtBatches[0]); len(errs) == 0 {
		t.Fatal("expected batch file mismatch when MaxLineChars is tampered")
	}
}

func TestSingleVsBatchedModeBoundaries(t *testing.T) {
	t.Run("0 chunks single mode 0 batches", func(t *testing.T) {
		m := makeTestManifest()
		b := BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 10000})
		if b.Index.Mode != LLMModeSingle || b.Index.Batching.TotalBatches != 0 || len(b.Batches) != 0 {
			t.Fatalf("unexpected 0-chunk result: mode=%s total_batches=%d batch_files=%d",
				b.Index.Mode, b.Index.Batching.TotalBatches, len(b.Batches))
		}
		if err := ValidateBatchAllocation(m, b); err != nil {
			t.Fatalf("ValidateBatchAllocation failed: %v", err)
		}
	})

	t.Run("1 chunk single mode 1 batch", func(t *testing.T) {
		m := makeTestManifest(makeChunk("c_0001", "a.go", "return 1"))
		b := BuildLLMInput(m, LLMInputOptions{BatchSize: 2, MaxBatchChars: 10000})
		if b.Index.Mode != LLMModeSingle || b.Index.Batching.TotalBatches != 1 || len(b.Batches) != 0 {
			t.Fatalf("unexpected 1-chunk result: mode=%s total_batches=%d batch_files=%d",
				b.Index.Mode, b.Index.Batching.TotalBatches, len(b.Batches))
		}
		if err := ValidateBatchAllocation(m, b); err != nil {
			t.Fatalf("ValidateBatchAllocation failed: %v", err)
		}
	})

	t.Run("exact BatchSize stays single mode", func(t *testing.T) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
			makeChunk("c_0003", "c.go", "return 3"),
		)
		b := BuildLLMInput(m, LLMInputOptions{BatchSize: 3, MaxBatchChars: 100000})
		if b.Index.Mode != LLMModeSingle || b.Index.Batching.TotalBatches != 1 || len(b.Batches) != 0 {
			t.Fatalf("expected single mode with 1 batch at exact BatchSize, got mode=%s total_batches=%d batch_files=%d",
				b.Index.Mode, b.Index.Batching.TotalBatches, len(b.Batches))
		}
		if err := ValidateBatchAllocation(m, b); err != nil {
			t.Fatalf("ValidateBatchAllocation failed: %v", err)
		}
	})

	t.Run("BatchSize+1 triggers batched mode with 2 batches", func(t *testing.T) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
			makeChunk("c_0003", "c.go", "return 3"),
			makeChunk("c_0004", "d.go", "return 4"),
		)
		b := BuildLLMInput(m, LLMInputOptions{BatchSize: 3, MaxBatchChars: 100000})
		if b.Index.Mode != LLMModeBatched || b.Index.Batching.TotalBatches != 2 || len(b.Batches) != 2 {
			t.Fatalf("expected batched mode with 2 batches at BatchSize+1, got mode=%s total_batches=%d batch_files=%d",
				b.Index.Mode, b.Index.Batching.TotalBatches, len(b.Batches))
		}
		if err := ValidateBatchAllocation(m, b); err != nil {
			t.Fatalf("ValidateBatchAllocation failed: %v", err)
		}
	})

	t.Run("exact MaxBatchChars boundary vs +1 char", func(t *testing.T) {
		m := makeTestManifest(
			makeChunk("c_0001", "a.go", "return 1"),
			makeChunk("c_0002", "b.go", "return 2"),
		)
		base := BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: 100000})
		exact := base.Index.Batching.Batches[0].EstimatedChars

		atLimit := BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: exact})
		if atLimit.Index.Mode != LLMModeSingle || atLimit.Index.Batching.TotalBatches != 1 {
			t.Fatalf("expected single mode at exact MaxBatchChars (%d), got mode=%s total_batches=%d",
				exact, atLimit.Index.Mode, atLimit.Index.Batching.TotalBatches)
		}
		if err := ValidateBatchAllocation(m, atLimit); err != nil {
			t.Fatalf("ValidateBatchAllocation at limit failed: %v", err)
		}

		overByOne := BuildLLMInput(m, LLMInputOptions{BatchSize: 10, MaxBatchChars: exact - 1})
		if overByOne.Index.Mode != LLMModeBatched || overByOne.Index.Batching.TotalBatches != 2 {
			t.Fatalf("expected batched mode with 2 batches at MaxBatchChars=%d (1 char under total %d), got mode=%s total_batches=%d",
				exact-1, exact, overByOne.Index.Mode, overByOne.Index.Batching.TotalBatches)
		}
		if err := ValidateBatchAllocation(m, overByOne); err != nil {
			t.Fatalf("ValidateBatchAllocation over limit failed: %v", err)
		}
	})
}
