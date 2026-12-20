package editor

import (
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func TestPropertyBuildLinksRejectsUnsafePathsAndUnavailable(t *testing.T) {
	badPaths := []string{
		"",
		"/etc/passwd",
		"../outside.go",
		"pkg/../../outside.go",
		`pkg\file.go`,
		"C:/Windows/win.ini",
		"a\x00b.go",
		"pkg/",
	}
	for _, p := range badPaths {
		c := manifest.Chunk{
			MappingStatus: manifest.MappingExact,
			Location: manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: p, StartLine: 10, EndLine: 12},
			},
		}
		if links := BuildLinks("/repo", c); links != nil {
			t.Fatalf("expected nil links for unsafe path %q, got %+v", p, links)
		}
	}

	// Valid path produces both vscode:// and cursor:// links with expected line.
	good := manifest.Chunk{
		MappingStatus: manifest.MappingExact,
		Location: manifest.ChunkLocation{
			New: &manifest.SourceLocation{Path: "pkg/my file.go", StartLine: 42, EndLine: 50},
		},
	}
	links := BuildLinks("/repo", good)
	if links == nil {
		t.Fatal("expected non-nil links for valid chunk")
	}
	if links.VSCode != "vscode://file/repo/pkg/my%20file.go:42" || links.Cursor != "cursor://file/repo/pkg/my%20file.go:42" {
		t.Fatalf("unexpected links: %+v", links)
	}
}
