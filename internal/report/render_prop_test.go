package report

import (
	"encoding/json"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/tour"
)

func extractScriptJSON(t *testing.T, html string) string {
	t.Helper()
	const prefix = `<script id="codetour-data" type="application/json">`
	const suffix = `</script>`
	start := strings.Index(html, prefix)
	if start < 0 {
		t.Fatal("missing embedded codetour-data script tag")
	}
	rest := html[start+len(prefix):]
	end := strings.Index(rest, suffix)
	if end < 0 {
		t.Fatal("missing closing </script> for codetour-data")
	}
	return rest[:end]
}

func TestPropertyRenderRoundTripAndXSSSafety(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261220, 5))
	tokens := []string{
		"</script>",
		"<script>alert(1)</script>",
		"<!--",
		"-->",
		"\u2028",
		"\u2029",
		"__CODETOUR_DATA__",
		`"quote"`,
		`\backslash\`,
		"中文🚀",
		"normal text",
	}

	for iter := range 100 {
		var sb strings.Builder
		for range 1 + rng.IntN(6) {
			sb.WriteString(tokens[rng.IntN(len(tokens))])
			sb.WriteString(" ")
		}
		adversarial := sb.String()
		p := Payload{
			GeneratedAt:   "2026-01-01T00:00:00Z",
			DefaultEditor: "vscode",
			Manifest: manifest.Manifest{
				SchemaVersion: "1.0",
				Chunks: []manifest.Chunk{
					{ID: "c_0001", Path: "a.go", Language: "go", Kind: "function", ChangeType: "modified", MappingStatus: manifest.MappingExact},
				},
			},
			Tour: tour.Tour{
				SchemaVersion: "1.0",
				Overview:      adversarial,
				Sections:      []tour.Section{{ID: "s_001", Title: adversarial, Summary: adversarial, ChunkIDs: []string{"c_0001"}, Confidence: "high"}},
			},
		}

		out, err := Render(p)
		if err != nil {
			t.Fatalf("iter %d: Render error: %v", iter, err)
		}
		html := string(out)
		if !strings.Contains(html, `"__CODETOUR_DATA__"`) {
			t.Fatalf("iter %d: JS sentinel corrupted", iter)
		}
		embedded := extractScriptJSON(t, html)
		if strings.Contains(embedded, "</") || strings.Contains(embedded, "<!--") {
			t.Fatalf("iter %d: unsafe sequence leaked in embedded script JSON", iter)
		}
		var got Payload
		if err := json.Unmarshal([]byte(embedded), &got); err != nil {
			t.Fatalf("iter %d: embedded JSON invalid: %v", iter, err)
		}
		if got.Tour.Overview != adversarial || got.Tour.Sections[0].Title != adversarial {
			t.Fatalf("iter %d: round-trip mismatch", iter)
		}
	}
}
