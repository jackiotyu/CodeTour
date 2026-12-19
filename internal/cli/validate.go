package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/tour"
)

func runValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	manifestPath := fs.String("manifest", filepath.Join(".codetour", "current", "manifest.json"), "path to manifest.json")
	tourPath := fs.String("tour", filepath.Join(".codetour", "current", "tour.json"), "path to tour.json")
	llmInputPath := fs.String("llm-input", "", "optional path to llm-input.json (defaults to sibling of manifest.json if present)")
	batchesOnly := fs.Bool("batches-only", false, "validate Stage 1 batch summaries only (skip tour.json)")
	snapshotPath := fs.String("snapshot", "", "optional path to snapshot.json to check freshness")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	mBytes, err := os.ReadFile(*manifestPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: read manifest %s: %v\n", *manifestPath, err)
		return 1
	}
	var m manifest.Manifest
	if err := json.Unmarshal(mBytes, &m); err != nil {
		fmt.Fprintf(stderr, "error: parse manifest %s: %v\n", *manifestPath, err)
		return 1
	}

	llmPath := *llmInputPath
	explicitLLM := llmPath != ""
	if !explicitLLM {
		llmPath = filepath.Join(filepath.Dir(*manifestPath), "llm-input.json")
	}

	batchCount := 0
	batchedMode := false
	llmBytes, err := os.ReadFile(llmPath)
	if err != nil {
		if explicitLLM || !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "error: read llm-input %s: %v\n", llmPath, err)
			return 1
		}
	} else {
		var llm manifest.LLMInput
		if err := json.Unmarshal(llmBytes, &llm); err != nil {
			fmt.Fprintf(stderr, "error: parse llm-input %s: %v\n", llmPath, err)
			return 1
		}
		if llm.Mode == manifest.LLMModeBatched {
			batchedMode = true
			summaries, sErrs, sErr := tour.ValidateAllBatchSummaries(m, llm, filepath.Dir(llmPath))
			if sErr != nil {
				fmt.Fprintf(stderr, "Batch summary validation FAILED (%d issue(s)):\n", len(sErrs))
				for _, e := range sErrs {
					fmt.Fprintf(stderr, "  - %s\n", e)
				}
				return 1
			}
			batchCount = len(summaries)
		}
	}

	if *snapshotPath != "" {
		snapBytes, err := os.ReadFile(*snapshotPath)
		if err != nil {
			fmt.Fprintf(stderr, "error: read snapshot %s: %v\n", *snapshotPath, err)
			return 1
		}
		var snap manifest.Snapshot
		if err := json.Unmarshal(snapBytes, &snap); err != nil {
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
