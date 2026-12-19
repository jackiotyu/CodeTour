package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
	"github.com/codetour/codetour/internal/tour"
)

func runValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	manifestPath := fs.String("manifest", filepath.Join(".codetour", "current", "manifest.json"), "path to manifest.json")
	tourPath := fs.String("tour", filepath.Join(".codetour", "current", "tour.json"), "path to tour.json")
	llmInputPath := fs.String("llm-input", "", "optional path to llm-input.json (defaults to sibling of manifest.json if present)")
	batchesOnly := fs.Bool("batches-only", false, "validate Stage 1 batch summaries only (skip tour.json)")
	batchNum := fs.Int("batch", 0, "validate a single 1-indexed Stage 1 batch input and summary (skip other batches and tour.json)")
	snapshotPath := fs.String("snapshot", "", "optional path to snapshot.json to check freshness")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *batchNum < 0 {
		fmt.Fprintf(stderr, "error: invalid --batch %d (must be >= 1)\n", *batchNum)
		return 2
	}

	mBytes, err := os.ReadFile(*manifestPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: read manifest %s: %v\n", *manifestPath, err)
		return 1
	}
	var m manifest.Manifest
	if err := schema.DecodeStrictJSON(mBytes, &m); err != nil {
		fmt.Fprintf(stderr, "error: parse manifest %s: %v\n", *manifestPath, err)
		return 1
	}

	llmPath := *llmInputPath
	explicitLLM := llmPath != ""
	if !explicitLLM {
		llmPath = filepath.Join(filepath.Dir(*manifestPath), "llm-input.json")
	}

	if *batchNum > 0 {
		if err := validateSingleBatch(m, llmPath, *batchNum, stdout, stderr); err != nil {
			return 1
		}
		return 0
	}

	llmArtifacts, llmErrs, err := loadAndValidateLLMArtifacts(m, llmPath, explicitLLM)
	if err != nil {
		if len(llmErrs) > 0 {
			fmt.Fprintf(stderr, "LLM artifacts validation FAILED (%d issue(s)):\n", len(llmErrs))
			for _, e := range llmErrs {
				fmt.Fprintf(stderr, "  - %s\n", e)
			}
		} else {
			fmt.Fprintf(stderr, "error: %v\n", err)
		}
		return 1
	}
	batchedMode := llmArtifacts.Mode == manifest.LLMModeBatched
	batchCount := llmArtifacts.BatchCount

	if *snapshotPath != "" {
		snapBytes, err := os.ReadFile(*snapshotPath)
		if err != nil {
			fmt.Fprintf(stderr, "error: read snapshot %s: %v\n", *snapshotPath, err)
			return 1
		}
		var snap manifest.Snapshot
		if err := schema.DecodeStrictJSON(snapBytes, &snap); err != nil {
			fmt.Fprintf(stderr, "error: parse snapshot %s: %v\n", *snapshotPath, err)
			return 1
		}
		freshness := manifest.CheckFreshness(snap)
		if freshness.IsStale {
			fmt.Fprintln(stderr, "error: source snapshot is stale; re-run `codetour prepare`:")
			for _, r := range freshness.Reasons {
				fmt.Fprintf(stderr, "  - %s\n", r)
			}
			return 1
		}
	}

	if *batchesOnly {
		if batchedMode {
			fmt.Fprintf(stdout, "Batch validation OK: %d/%d batch(es) completed.\n", batchCount, batchCount)
		} else {
			fmt.Fprintln(stdout, "Batch validation OK: single-batch mode (no separate batch summaries required).")
		}
		return 0
	}

	tBytes, err := os.ReadFile(*tourPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: read tour %s: %v\n", *tourPath, err)
		return 1
	}

	tr, errs, err := tour.Validate(m, tBytes)
	if err != nil {
		fmt.Fprintf(stderr, "Validation FAILED (%d issue(s)):\n", len(errs))
		for _, e := range errs {
			fmt.Fprintf(stderr, "  - %s\n", e)
		}
		return 1
	}

	if batchedMode {
		fmt.Fprintf(stdout, "Validation OK: %d batch(es), %d section(s), %d risk(s), %d question(s), %d/%d chunk(s) covered.\n",
			batchCount, len(tr.Sections), len(tr.Risks), len(tr.Questions), len(m.Chunks), len(m.Chunks))
	} else {
		fmt.Fprintf(stdout, "Validation OK: %d section(s), %d risk(s), %d question(s), %d/%d chunk(s) covered.\n",
			len(tr.Sections), len(tr.Risks), len(tr.Questions), len(m.Chunks), len(m.Chunks))
	}
	return 0
}
