package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/codetour/codetour/internal/editor"
	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/report"
	"github.com/codetour/codetour/internal/tour"
)

func runRender(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("render", flag.ContinueOnError)
	fs.SetOutput(stderr)

	inputDir := fs.String("input", filepath.Join(".codetour", "current"), "directory containing snapshot.json, manifest.json, and tour.json")
	openBrowser := fs.Bool("open", false, "open report.html in the default browser")
	defaultEditor := fs.String("editor", "vscode", "default editor for deep links: vscode or cursor")
	allowStale := fs.Bool("allow-stale", false, "still render when snapshot is stale (disables stale line locations and links)")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *defaultEditor != "vscode" && *defaultEditor != "cursor" {
		fmt.Fprintf(stderr, "error: unsupported editor %q (expected vscode or cursor)\n", *defaultEditor)
		return 2
	}

	snapPath := filepath.Join(*inputDir, "snapshot.json")
	manifestPath := filepath.Join(*inputDir, "manifest.json")
	tourPath := filepath.Join(*inputDir, "tour.json")

	snapBytes, err := os.ReadFile(snapPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: read %s: %v\n", snapPath, err)
		return 1
	}
	var snap manifest.Snapshot
	if err := json.Unmarshal(snapBytes, &snap); err != nil {
		fmt.Fprintf(stderr, "error: parse %s: %v\n", snapPath, err)
		return 1
	}

	mBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: read %s: %v\n", manifestPath, err)
		return 1
	}
	var m manifest.Manifest
	if err := json.Unmarshal(mBytes, &m); err != nil {
		fmt.Fprintf(stderr, "error: parse %s: %v\n", manifestPath, err)
		return 1
	}

	llmPath := filepath.Join(*inputDir, "llm-input.json")
	if llmBytes, err := os.ReadFile(llmPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "error: read %s: %v\n", llmPath, err)
			return 1
		}
	} else {
		var llm manifest.LLMInput
		if err := json.Unmarshal(llmBytes, &llm); err != nil {
			fmt.Fprintf(stderr, "error: parse %s: %v\n", llmPath, err)
			return 1
		}
		if llm.Mode == manifest.LLMModeBatched {
			if _, sErrs, sErr := tour.ValidateAllBatchSummaries(m, llm, *inputDir); sErr != nil {
				fmt.Fprintf(stderr, "error: batch summaries failed validation (%d issue(s)):\n", len(sErrs))
				for _, e := range sErrs {
					fmt.Fprintf(stderr, "  - %s\n", e)
				}
				return 1
			}
		}
	}

	tBytes, err := os.ReadFile(tourPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: read %s: %v\n", tourPath, err)
		return 1
	}
	tr, errs, err := tour.Validate(m, tBytes)
	if err != nil {
		fmt.Fprintf(stderr, "error: tour.json failed validation (%d issue(s)):\n", len(errs))
		for _, e := range errs {
			fmt.Fprintf(stderr, "  - %s\n", e)
		}
		return 1
	}

	freshness := manifest.CheckFreshness(snap)
	if freshness.IsStale && !*allowStale {
		fmt.Fprintln(stderr, "error: source snapshot is stale; re-run `codetour prepare` before rendering:")
		for _, r := range freshness.Reasons {
			fmt.Fprintf(stderr, "  - %s\n", r)
		}
		return 1
	}

	staleSet := map[string]bool{}
	if freshness.IsStale {
		for _, f := range freshness.ChangedFiles {
			staleSet[f] = true
		}
	}

	links := make(map[string]editor.Links, len(m.Chunks))
	for i := range m.Chunks {
		c := &m.Chunks[i]
		if freshness.IsStale && (len(staleSet) == 0 || staleSet[c.Path]) {
			c.MappingStatus = manifest.MappingUnavailable
			c.MappingReason = "source changed since snapshot; line numbers may be stale"
			continue
		}
		if l := editor.BuildLinks(snap.RepoRoot, *c); l != nil {
			links[c.ID] = *l
		}
	}

	htmlBytes, err := report.Render(report.Payload{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		DefaultEditor: *defaultEditor,
		Freshness:     freshness,
		Manifest:      m,
		Tour:          *tr,
		EditorLinks:   links,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: render report: %v\n", err)
		return 1
	}

	outPath := filepath.Join(*inputDir, "report.html")
	if err := os.WriteFile(outPath, htmlBytes, 0o644); err != nil {
		fmt.Fprintf(stderr, "error: write %s: %v\n", outPath, err)
		return 1
	}

	absOut, err := filepath.Abs(outPath)
	if err != nil {
		absOut = outPath
	}
	fmt.Fprintf(stdout, "Report generated: %s\n", absOut)

	if *openBrowser {
		if err := editor.OpenBrowser(absOut); err != nil {
			fmt.Fprintf(stderr, "warning: could not open browser automatically: %v\n", err)
		}
	}
	return 0
}
