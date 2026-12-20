package report

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codetour/codetour/internal/editor"
	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/tour"
)

const (
	dataPlaceholder = "__CODETOUR_DATA__"
	dataScriptTag   = `<script id="codetour-data" type="application/json">` + dataPlaceholder + `</script>`
)

// Payload is the complete self-contained dataset embedded into report.html.
type Payload struct {
	GeneratedAt   string                   `json:"generated_at"`
	DefaultEditor string                   `json:"default_editor"`
	Freshness     manifest.FreshnessReport `json:"freshness"`
	Manifest      manifest.Manifest        `json:"manifest"`
	Tour          tour.Tour                `json:"tour"`
	EditorLinks   map[string]editor.Links  `json:"editor_links"`
}

// Render injects Payload safely into the embedded single-file HTML template.
func Render(p Payload) ([]byte, error) {
	if p.EditorLinks == nil {
		p.EditorLinks = map[string]editor.Links{}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal report payload: %w", err)
	}
	safe := escapeForScriptTag(string(raw))
	if count := strings.Count(templateHTML, dataScriptTag); count != 1 {
		return nil, fmt.Errorf("report template must contain exactly one %q tag (found %d)", dataScriptTag, count)
	}
	replacement := `<script id="codetour-data" type="application/json">` + safe + `</script>`
	html := strings.Replace(templateHTML, dataScriptTag, replacement, 1)
	return []byte(html), nil
}

// escapeForScriptTag prevents </script> breakouts, HTML comments, and JS line-separator bugs
// while keeping the output strictly valid RFC 8259 JSON.
func escapeForScriptTag(s string) string {
	r := strings.NewReplacer(
		"</", `\u003c/`,
		"<!--", `\u003c!--`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	)
	return r.Replace(s)
}
