package manifest

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPropertyBuildAndValidateLLMInput(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261220, 2))
	langs := []string{"go", "typescript", "tsx"}

	for iter := range 200 {
		nChunks := 1 + rng.IntN(40)
		chunks := make([]Chunk, nChunks)
		for i := range nChunks {
			nLines := rng.IntN(30)
			lines := make([]DiffLine, nLines)
			for ln := range nLines {
				code := fmt.Sprintf("v%d := %s", ln, strings.Repeat("α", rng.IntN(20)))
				lines[ln] = DiffLine{Type: "added", NewLine: ln + 1, Code: code}
			}
			chunks[i] = Chunk{
				ID:            fmt.Sprintf("c_%04d", i+1),
				Path:          fmt.Sprintf("pkg/f_%02d.go", rng.IntN(10)),
				Language:      langs[rng.IntN(len(langs))],
				Kind:          "function",
				Symbol:        fmt.Sprintf("Fn%d", i+1),
				ChangeType:    "modified",
				MappingStatus: MappingExact,
				DiffHunks:     []DiffHunk{{NewStart: 1, NewCount: max(nLines, 1), Lines: lines}},
			}
		}
		m := Manifest{
			SchemaVersion: SchemaVersion,
			GeneratedAt:   "2026-01-01T00:00:00Z",
			Repository:    RepositoryInfo{Scope: "worktree", Languages: []string{"go"}},
			Stats:         Stats{FilesTotal: 1, ChunksTotal: nChunks, ExactChunks: nChunks},
			Chunks:        chunks,
		}
		opts := LLMInputOptions{
			MaxExcerptLines: 1 + rng.IntN(25),
			MaxExcerptChars: 50 + rng.IntN(600),
			MaxLineChars:    10 + rng.IntN(120),
			BatchSize:       1 + rng.IntN(12),
			MaxBatchChars:   200 + rng.IntN(5000),
		}

		bundle := BuildLLMInput(m, opts)
		if err := ValidateBatchAllocation(m, bundle); err != nil {
			t.Fatalf("iter %d: valid bundle rejected: %v", iter, err)
		}

		// Tampering estimated_chars must always be rejected.
		if len(bundle.Index.Batching.Batches) > 0 {
			tampered := bundle
			tampered.Index.Batching.Batches = append([]LLMBatch(nil), bundle.Index.Batching.Batches...)
			tampered.Index.Batching.Batches[0].EstimatedChars++
			if err := ValidateLLMInputAgainstManifest(m, tampered.Index); err == nil {
				t.Fatalf("iter %d: tampered estimated_chars accepted", iter)
			}
		}

		// Tampering stats.files_total must always be rejected.
		badStats := bundle.Index
		badStats.Stats.FilesTotal++
		if err := ValidateLLMInputAgainstManifest(m, badStats); err == nil {
			t.Fatalf("iter %d: tampered stats.files_total accepted", iter)
		}

		// Tampering any constraint in batched mode must always be rejected.
		if bundle.Index.Mode == LLMModeBatched && len(bundle.Batches) > 0 {
			badBatch := bundle
			badBatch.Batches = append([]LLMBatchFile(nil), bundle.Batches...)
			badBatch.Batches[0].Constraints.FailOnBatchError = false
			if err := ValidateBatchAllocation(m, badBatch); err == nil {
				t.Fatalf("iter %d: tampered batch constraints accepted", iter)
			}
		}
	}
}

func TestPropertyBuildExcerptBoundsAndContiguity(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261220, 3))

	for iter := range 300 {
		numHunks := 1 + rng.IntN(4)
		hunks := make([]DiffHunk, numHunks)
		totalReal := 0
		for hi := range numHunks {
			nLines := 1 + rng.IntN(20)
			lines := make([]DiffLine, nLines)
			for li := range nLines {
				// Mix short lines with occasional huge lines to exercise tail-budget boundary.
				ln := 5 + rng.IntN(12)
				if rng.IntN(6) == 0 {
					ln = 200 + rng.IntN(200)
				}
				lines[li] = DiffLine{Type: "added", NewLine: li + 1, Code: strings.Repeat("中", ln)}
				totalReal++
			}
			hunks[hi] = DiffHunk{NewStart: 1, NewCount: nLines, Lines: lines}
		}
		maxLines := 1 + rng.IntN(20)
		maxChars := 100 + rng.IntN(800)
		maxLineChars := 30 + rng.IntN(150)

		excerpt, gotTotal, gotChars, _ := buildExcerpt(hunks, maxLines, maxChars, maxLineChars)
		if gotTotal != totalReal {
			t.Fatalf("iter %d: totalLines got %d, want %d", iter, gotTotal, totalReal)
		}
		if len(excerpt) > maxLines {
			t.Fatalf("iter %d: excerpt length %d exceeds maxLines %d", iter, len(excerpt), maxLines)
		}
		if gotChars != countRunes(excerpt) {
			t.Fatalf("iter %d: excerptChars %d != countRunes %d", iter, gotChars, countRunes(excerpt))
		}
		for _, dl := range excerpt {
			if !utf8.ValidString(dl.Code) {
				t.Fatalf("iter %d: invalid UTF-8 in excerpt", iter)
			}
		}
	}
}

func TestPropertyValidateArtifactRelPathSafety(t *testing.T) {
	bad := []string{
		"",
		"/etc/passwd",
		"../secret",
		"batches/../../secret",
		"batches/",
		`batches\batch_001.json`,
		"C:/Windows/System32/cmd.exe",
		"c:relative.json",
		"bad\x00path.json",
		".",
		"..",
	}
	for _, p := range bad {
		if _, err := ValidateArtifactRelPath(p); err == nil {
			t.Fatalf("expected unsafe path %q to be rejected", p)
		}
	}

	good := []string{
		"batches/batch_001.json",
		"./batches/batch_001.json",
		"batch-summaries/batch_001.summary.json",
		"manifest.json",
	}
	for _, p := range good {
		c1, err := ValidateArtifactRelPath(p)
		if err != nil {
			t.Fatalf("expected valid path %q to pass: %v", p, err)
		}
		c2, err := ValidateArtifactRelPath(c1)
		if err != nil || c2 != c1 {
			t.Fatalf("ValidateArtifactRelPath not idempotent for %q: %q -> %q (err=%v)", p, c1, c2, err)
		}
	}
}
