package schema

import (
	"encoding/json"
	"fmt"
	"testing"
)

func BenchmarkDecodeAndValidateLargeJSON(b *testing.B) {
	type line struct {
		Type    string `json:"type"`
		NewLine int    `json:"new_line,omitempty"`
		Code    string `json:"code"`
	}
	type hunk struct {
		OldStart int    `json:"old_start"`
		OldCount int    `json:"old_count"`
		NewStart int    `json:"new_start"`
		NewCount int    `json:"new_count"`
		Lines    []line `json:"lines"`
	}
	type chunk struct {
		ID            string `json:"chunk_id"`
		Path          string `json:"path"`
		Language      string `json:"language"`
		Kind          string `json:"kind"`
		ChangeType    string `json:"change_type"`
		MappingStatus string `json:"mapping_status"`
		IsBinary      bool   `json:"is_binary"`
		Truncated     bool   `json:"truncated"`
		Location      struct {
			New struct {
				Path      string `json:"path"`
				StartLine int    `json:"start_line"`
				EndLine   int    `json:"end_line"`
			} `json:"new"`
		} `json:"location"`
		DiffHunks []hunk `json:"diff_hunks"`
	}
	type manifestDoc struct {
		SchemaVersion string `json:"schema_version"`
		GeneratedAt   string `json:"generated_at"`
		Repository    struct {
			Scope     string   `json:"scope"`
			Languages []string `json:"languages"`
		} `json:"repository"`
		Stats struct {
			FilesTotal        int `json:"files_total"`
			ChunksTotal       int `json:"chunks_total"`
			ExactChunks       int `json:"exact_chunks"`
			FallbackChunks    int `json:"fallback_chunks"`
			UnavailableChunks int `json:"unavailable_chunks"`
			BinaryFiles       int `json:"binary_files"`
			UnsupportedFiles  int `json:"unsupported_files"`
		} `json:"stats"`
		Files  []struct{} `json:"files"`
		Chunks []chunk    `json:"chunks"`
	}

	var doc manifestDoc
	doc.SchemaVersion = "1.0"
	doc.GeneratedAt = "2026-01-01T00:00:00Z"
	doc.Repository.Scope = "worktree"
	doc.Repository.Languages = []string{"go"}
	doc.Stats.ChunksTotal = 300
	doc.Stats.ExactChunks = 300
	doc.Files = []struct{}{}
	for i := range 300 {
		var c chunk
		c.ID = fmt.Sprintf("c_%04d", i+1)
		c.Path = fmt.Sprintf("pkg/f_%03d.go", i)
		c.Language = "go"
		c.Kind = "function"
		c.ChangeType = "modified"
		c.MappingStatus = "exact"
		c.Location.New.Path = c.Path
		c.Location.New.StartLine = 1
		c.Location.New.EndLine = 20
		lines := make([]line, 20)
		for ln := range 20 {
			lines[ln] = line{Type: "added", NewLine: ln + 1, Code: fmt.Sprintf("x := %d", ln)}
		}
		c.DiffHunks = []hunk{{NewStart: 1, NewCount: 20, Lines: lines}}
		doc.Chunks = append(doc.Chunks, c)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ResetTimer()
	for range b.N {
		var out manifestDoc
		if err := DecodeStrictJSON(raw, &out); err != nil {
			b.Fatal(err)
		}
		if err := ValidateManifest(raw); err != nil {
			b.Fatal(err)
		}
	}
}
