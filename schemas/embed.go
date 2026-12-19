package schemas

import "embed"

// FS embeds the canonical JSON Schema files for validation at runtime.
//
//go:embed *.schema.json
var FS embed.FS
