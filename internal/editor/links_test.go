package editor

import (
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func TestBuildLinks(t *testing.T) {
	t.Run("nil when mapping unavailable", func(t *testing.T) {
		c := manifest.Chunk{
			MappingStatus: manifest.MappingUnavailable,
			Location: manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: "a.go", StartLine: 10, EndLine: 20},
			},
		}
		if got := BuildLinks("/repo", c); got != nil {
			t.Fatalf("expected nil links for unavailable chunk, got %+v", got)
		}
	})

	t.Run("nil when new location is nil", func(t *testing.T) {
		c := manifest.Chunk{
			MappingStatus: manifest.MappingExact,
			Location: manifest.ChunkLocation{
				Old: &manifest.SourceLocation{Path: "deleted.go", StartLine: 1, EndLine: 5},
			},
		}
		if got := BuildLinks("/repo", c); got != nil {
			t.Fatalf("expected nil links for deleted chunk, got %+v", got)
		}
	})

	t.Run("encodes paths and clamps start line", func(t *testing.T) {
		c := manifest.Chunk{
			MappingStatus: manifest.MappingExact,
			Location: manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: "dir with spaces/file#1.ts", StartLine: 0, EndLine: 5},
			},
		}
		got := BuildLinks("/tmp/my repo", c)
		if got == nil {
			t.Fatal("expected non-nil links")
		}
		wantVS := "vscode://file/tmp/my%20repo/dir%20with%20spaces/file%231.ts:1"
		wantCU := "cursor://file/tmp/my%20repo/dir%20with%20spaces/file%231.ts:1"
		if got.VSCode != wantVS {
			t.Fatalf("VSCode = %q, want %q", got.VSCode, wantVS)
		}
		if got.Cursor != wantCU {
			t.Fatalf("Cursor = %q, want %q", got.Cursor, wantCU)
		}
	})
}
