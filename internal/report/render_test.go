package report

import (
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/tour"
)

func TestRenderSelfContainedAndEscapesXSS(t *testing.T) {
	xss := `</script><script>alert("xss")</script><!-- comment`
	p := Payload{
		GeneratedAt:   "2026-01-01T00:00:00Z",
		DefaultEditor: "vscode",
		Freshness:     manifest.FreshnessReport{IsStale: true, Reasons: []string{"file changed"}},
		Manifest: manifest.Manifest{
			SchemaVersion: "1.0",
			Chunks: []manifest.Chunk{
				{ID: "c_0001", Path: "a.ts", Language: "typescript", Kind: "function", ChangeType: "modified", MappingStatus: manifest.MappingExact},
			},
		},
		Tour: tour.Tour{
			SchemaVersion: "1.0",
			Overview:      xss,
			Sections: []tour.Section{
				{ID: "s_001", Title: "T", Summary: "S", ChunkIDs: []string{"c_0001"}, Confidence: "high"},
			},
		},
	}

	out, err := Render(p)
	if err != nil {
		t.Fatalf("Render error: %v", err)
	}
	html := string(out)

	if strings.Contains(html, "</script><script>alert") {
		t.Fatal("XSS payload was not safely escaped inside script tag")
	}
	if !strings.Contains(html, `<\/script>`) && !strings.Contains(html, `\u003c/script\u003e`) {
		t.Fatal("expected escaped closing script sequence")
	}
	for _, pattern := range []string{`src="https://`, `src="http://`, `href="https://`, `href="http://`, `url("http`, `url('http`} {
		if strings.Contains(html, pattern) {
			t.Fatalf("generated HTML must not depend on external URLs (found %q)", pattern)
		}
	}
	if !strings.Contains(html, `"is_stale":true`) {
		t.Fatal("expected stale snapshot flag in embedded payload")
	}
}
