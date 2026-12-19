package cli

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/codetour/codetour/internal/chunk"
	"github.com/codetour/codetour/internal/git"
	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

func runPrepare(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("prepare", flag.ContinueOnError)
	fs.SetOutput(stderr)

	scope := fs.String("scope", "worktree", "comparison scope: worktree or staged")
	baseRef := fs.String("base", "", "compare against base git ref (includes working tree and untracked files)")
	outDir := fs.String("out", filepath.Join(".codetour", "current"), "output directory")
	repoDir := fs.String("repo", ".", "path inside the git repository")
	maxExcerptLines := fs.Int("max-excerpt-lines", manifest.DefaultMaxExcerptLines, "max diff lines per chunk in llm-input.json")
	batchSize := fs.Int("batch-size", manifest.DefaultBatchSize, "number of chunks per batch in llm-input.json")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	root, err := git.RepoRoot(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	res, err := git.CollectChanges(root, git.Options{
		Scope:   git.Scope(*scope),
		BaseRef: *baseRef,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if len(res.Files) == 0 {
		fmt.Fprintln(stderr, "error: no changes detected")
		return 1
	}

	snap := manifest.BuildSnapshot(res)
	m := chunk.BuildManifest(res)
	llm := manifest.BuildLLMInput(m, manifest.LLMInputOptions{
		MaxExcerptLines: *maxExcerptLines,
		BatchSize:       *batchSize,
	})

	snapBytes, err := marshalPretty(snap)
	if err != nil {
		fmt.Fprintf(stderr, "error: marshal snapshot: %v\n", err)
		return 1
	}
	manifestBytes, err := marshalPretty(m)
	if err != nil {
		fmt.Fprintf(stderr, "error: marshal manifest: %v\n", err)
		return 1
	}
	if err := schema.ValidateManifest(manifestBytes); err != nil {
		fmt.Fprintf(stderr, "error: generated manifest failed schema validation: %v\n", err)
		return 1
	}
	llmBytes, err := marshalPretty(llm)
	if err != nil {
		fmt.Fprintf(stderr, "error: marshal llm-input: %v\n", err)
		return 1
	}
	if err := schema.ValidateLLMInput(llmBytes); err != nil {
		fmt.Fprintf(stderr, "error: generated llm-input failed schema validation: %v\n", err)
		return 1
	}

	if err := writeJSONFile(filepath.Join(*outDir, "snapshot.json"), snapBytes); err != nil {
		fmt.Fprintf(stderr, "error: write snapshot.json: %v\n", err)
		return 1
	}
	if err := writeJSONFile(filepath.Join(*outDir, "manifest.json"), manifestBytes); err != nil {
		fmt.Fprintf(stderr, "error: write manifest.json: %v\n", err)
		return 1
	}
	if err := writeJSONFile(filepath.Join(*outDir, "llm-input.json"), llmBytes); err != nil {
		fmt.Fprintf(stderr, "error: write llm-input.json: %v\n", err)
		return 1
	}

	// Write explicit batch files when diff exceeds a single batch.
	if llm.Batching.TotalBatches > 1 {
		chunkByID := make(map[string]manifest.LLMChunk, len(llm.Chunks))
		for _, c := range llm.Chunks {
			chunkByID[c.ChunkID] = c
		}
		for _, b := range llm.Batching.Batches {
			batchChunks := make([]manifest.LLMChunk, 0, len(b.ChunkIDs))
			for _, id := range b.ChunkIDs {
				batchChunks = append(batchChunks, chunkByID[id])
			}
			batchPayload := map[string]any{
				"schema_version": llm.SchemaVersion,
				"batch_index":    b.BatchIndex,
				"total_batches":  llm.Batching.TotalBatches,
				"chunks":         batchChunks,
			}
			bb, err := marshalPretty(batchPayload)
			if err != nil {
				fmt.Fprintf(stderr, "error: marshal batch %d: %v\n", b.BatchIndex, err)
				return 1
			}
			batchPath := filepath.Join(*outDir, "batches", fmt.Sprintf("batch_%03d.json", b.BatchIndex))
			if err := writeJSONFile(batchPath, bb); err != nil {
				fmt.Fprintf(stderr, "error: write %s: %v\n", batchPath, err)
				return 1
			}
		}
	}

	fmt.Fprintf(stdout, "CodeTour prepared %d file(s), %d chunk(s) (exact: %d, fallback: %d, unavailable: %d, binary: %d, unsupported: %d)\nOutput: %s\n",
		m.Stats.FilesTotal,
		m.Stats.ChunksTotal,
		m.Stats.ExactChunks,
		m.Stats.FallbackChunks,
		m.Stats.UnavailableChunks,
		m.Stats.BinaryFiles,
		m.Stats.UnsupportedFiles,
		*outDir,
	)
	if llm.Batching.TotalBatches > 1 {
		fmt.Fprintf(stdout, "Batches: %d (written to %s)\n", llm.Batching.TotalBatches, filepath.Join(*outDir, "batches"))
	}
	return 0
}
