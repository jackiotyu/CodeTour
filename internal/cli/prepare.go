package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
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
	maxExcerptLines := fs.Int("max-excerpt-lines", manifest.DefaultMaxExcerptLines, "max diff lines per chunk in LLM excerpts")
	maxExcerptChars := fs.Int("max-excerpt-chars", manifest.DefaultMaxExcerptChars, "max chars per chunk excerpt in LLM input")
	batchSize := fs.Int("batch-size", manifest.DefaultBatchSize, "max number of chunks per batch")
	maxBatchChars := fs.Int("max-batch-chars", manifest.DefaultMaxBatchChars, "max estimated chars per batch")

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
	bundle := manifest.BuildLLMInput(m, manifest.LLMInputOptions{
		MaxExcerptLines: *maxExcerptLines,
		MaxExcerptChars: *maxExcerptChars,
		BatchSize:       *batchSize,
		MaxBatchChars:   *maxBatchChars,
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
	llmBytes, err := marshalPretty(bundle.Index)
	if err != nil {
		fmt.Fprintf(stderr, "error: marshal llm-input: %v\n", err)
		return 1
	}
	if err := schema.ValidateLLMInput(llmBytes); err != nil {
		fmt.Fprintf(stderr, "error: generated llm-input failed schema validation: %v\n", err)
		return 1
	}
	if err := manifest.ValidateBatchAllocation(m, bundle); err != nil {
		fmt.Fprintf(stderr, "error: batch allocation validation failed: %v\n", err)
		return 1
	}

	batchPayloads := make([][]byte, 0, len(bundle.Batches))
	for _, bf := range bundle.Batches {
		bb, err := marshalPretty(bf)
		if err != nil {
			fmt.Fprintf(stderr, "error: marshal batch %d: %v\n", bf.BatchIndex, err)
			return 1
		}
		if err := schema.ValidateLLMBatch(bb); err != nil {
			fmt.Fprintf(stderr, "error: generated batch %d failed schema validation: %v\n", bf.BatchIndex, err)
			return 1
		}
		batchPayloads = append(batchPayloads, bb)
	}

	// Clean stale batch inputs and summaries only after collection and validation succeed.
	if err := os.RemoveAll(filepath.Join(*outDir, "batches")); err != nil {
		fmt.Fprintf(stderr, "error: clean stale batches directory: %v\n", err)
		return 1
	}
	if err := os.RemoveAll(filepath.Join(*outDir, "batch-summaries")); err != nil {
		fmt.Fprintf(stderr, "error: clean stale batch-summaries directory: %v\n", err)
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

	if bundle.Index.Mode == manifest.LLMModeBatched {
		for i, bb := range batchPayloads {
			rel := filepath.FromSlash(bundle.Index.Batching.Batches[i].File)
			batchPath := filepath.Join(*outDir, rel)
			if err := writeJSONFile(batchPath, bb); err != nil {
				fmt.Fprintf(stderr, "error: write %s: %v\n", batchPath, err)
				return 1
			}
		}
	}

	fmt.Fprintf(stdout, "CodeTour prepared %d file(s), %d chunk(s) (exact: %d, fallback: %d, unavailable: %d, binary: %d, unsupported: %d)\nMode: %s\nOutput: %s\n",
		m.Stats.FilesTotal,
		m.Stats.ChunksTotal,
		m.Stats.ExactChunks,
		m.Stats.FallbackChunks,
		m.Stats.UnavailableChunks,
		m.Stats.BinaryFiles,
		m.Stats.UnsupportedFiles,
		bundle.Index.Mode,
		*outDir,
	)
	if bundle.Index.Mode == manifest.LLMModeBatched {
		fmt.Fprintf(stdout, "Batches: %d (written to %s)\n", bundle.Index.Batching.TotalBatches, filepath.Join(*outDir, "batches"))
	}
	return 0
}
