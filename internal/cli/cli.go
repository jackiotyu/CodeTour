package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Run dispatches the codetour subcommand and returns an exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "prepare":
		return runPrepare(args[1:], stdout, stderr)
	case "validate":
		return runValidate(args[1:], stdout, stderr)
	case "render":
		return runRender(args[1:], stdout, stderr)
	case "schema":
		return runSchema(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command: %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `CodeTour — Turn AI-generated diffs into an interactive, traceable code review tour.

Usage:
  codetour <command> [flags]

Commands:
  prepare   Extract git diff, parse ASTs, and generate snapshot/manifest/llm-input
  validate  Validate tour.json or batch summaries against JSON Schema and manifest constraints
  render    Generate self-contained interactive report.html (and optionally open it)
  schema    Print an embedded JSON Schema contract (manifest|llm-input|llm-batch|batch-summary|tour)

Run "codetour <command> --help" for command flags.`)
}

func writeJSONFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func marshalPretty(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
