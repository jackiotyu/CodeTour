package cli

import (
	"encoding/json"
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

	fmt.Fprintf(stdout, "Validation OK: %d section(s), %d risk(s), %d question(s), %d/%d chunk(s) covered.\n",
		len(tr.Sections), len(tr.Risks), len(tr.Questions), len(m.Chunks), len(m.Chunks))
	return 0
}
