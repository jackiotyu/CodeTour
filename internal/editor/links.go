package editor

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/codetour/codetour/internal/manifest"
)

// Links contains deterministic editor deep links generated from Manifest locations.
type Links struct {
	VSCode string `json:"vscode"`
	Cursor string `json:"cursor"`
}

// BuildLinks constructs vscode:// and cursor:// deep links for a chunk.
// Returns nil when the chunk has no current source location (e.g. deleted/unavailable/stale)
// or when the path fails relative artifact path safety checks.
func BuildLinks(repoRoot string, c manifest.Chunk) *Links {
	if c.MappingStatus == manifest.MappingUnavailable || c.Location.New == nil {
		return nil
	}
	rel, err := manifest.ValidateArtifactRelPath(c.Location.New.Path)
	if err != nil {
		return nil
	}
	abs := filepath.Join(repoRoot, filepath.FromSlash(rel))
	line := max(c.Location.New.StartLine, 1)
	encoded := encodeFilePath(abs)
	return &Links{
		VSCode: fmt.Sprintf("vscode://file/%s:%d", encoded, line),
		Cursor: fmt.Sprintf("cursor://file/%s:%d", encoded, line),
	}
}

func encodeFilePath(abs string) string {
	slash := strings.TrimPrefix(filepath.ToSlash(abs), "/")
	parts := strings.Split(slash, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}
