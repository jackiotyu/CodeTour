package cli

import (
	"flag"
	"fmt"
	"io"
	"slices"

	"github.com/codetour/codetour/schemas"
)

var schemaFileMap = map[string]string{
	"manifest":      "chunk-manifest.schema.json",
	"llm-input":     "llm-input.schema.json",
	"llm-batch":     "llm-batch.schema.json",
	"batch-summary": "batch-summary.schema.json",
	"tour":          "tour-output.schema.json",
}

func sortedSchemaNames() []string {
	names := make([]string, 0, len(schemaFileMap))
	for k := range schemaFileMap {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

func runSchema(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	list := fs.Bool("list", false, "list available schema names")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *list {
		for _, name := range sortedSchemaNames() {
			fmt.Fprintln(stdout, name)
		}
		return 0
	}

	rest := fs.Args()
	if len(rest) != 1 {
		fmt.Fprintf(stderr, "usage: codetour schema <name> (available: %v)\n", sortedSchemaNames())
		return 2
	}

	filename, ok := schemaFileMap[rest[0]]
	if !ok {
		fmt.Fprintf(stderr, "error: unknown schema %q (available: %v)\n", rest[0], sortedSchemaNames())
		return 2
	}

	raw, err := schemas.FS.ReadFile(filename)
	if err != nil {
		fmt.Fprintf(stderr, "error: read schema %s: %v\n", filename, err)
		return 1
	}
	_, _ = stdout.Write(raw)
	return 0
}
