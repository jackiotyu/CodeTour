package report

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/tour"
)

const expectedDataScriptTag = `<script id="codetour-data" type="application/json">__CODETOUR_DATA__</script>`

func TestRenderSelfContainedAndEscapesXSS(t *testing.T) {
	xss := "</script><script>alert(\"xss\")</script><!-- comment \u2028 line \u2029 para"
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
	if strings.Contains(html, "<!-- comment") {
		t.Fatal("HTML comment opener was not safely escaped inside script tag")
	}
	if strings.ContainsRune(html, '\u2028') || strings.ContainsRune(html, '\u2029') {
		t.Fatal("Unicode line/paragraph separators (U+2028/U+2029) must be escaped inside script tag")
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

func TestEmbeddedTemplateAndWebOfflineInvariants(t *testing.T) {
	if !strings.Contains(templateHTML, expectedDataScriptTag) {
		t.Fatalf("embedded internal/report/dist/index.html missing %s", expectedDataScriptTag)
	}
	// Bundled libraries (Vue, highlight.js) contain inert namespace/warning strings;
	// check that the embedded template never loads external runtime resources.
	for _, pattern := range []string{`src="https://`, `src="http://`, `href="https://`, `href="http://`, `url("http`, `url('http`, `url(http`, `fetch("http`, `fetch('http`, `@import "http`, `@import 'http`} {
		if strings.Contains(templateHTML, pattern) {
			t.Fatalf("embedded internal/report/dist/index.html must not reference external URLs (found %q)", pattern)
		}
	}

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path")
	}
	webDir := filepath.Join(filepath.Dir(thisFile), "..", "..", "web")
	webIndex, err := os.ReadFile(filepath.Join(webDir, "index.html"))
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	if !strings.Contains(string(webIndex), expectedDataScriptTag) {
		t.Fatalf("web/index.html missing %s", expectedDataScriptTag)
	}

	filesToCheck := []string{filepath.Join(webDir, "index.html")}
	err = filepath.WalkDir(filepath.Join(webDir, "src"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.Contains(path, "__tests__") || strings.HasSuffix(path, ".spec.ts") {
			return nil
		}
		filesToCheck = append(filesToCheck, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk web/src: %v", err)
	}

	for _, f := range filesToCheck {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		text := string(raw)
		if strings.Contains(text, "http://") || strings.Contains(text, "https://") {
			t.Errorf("%s: must not contain external http:// or https:// URLs", f)
		}
	}
}
