package schema_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/report"
	"github.com/codetour/codetour/internal/tour"
	"github.com/codetour/codetour/schemas"
)

func loadSchemaObject(t *testing.T, filename string) map[string]any {
	t.Helper()
	raw, err := schemas.FS.ReadFile(filename)
	if err != nil {
		t.Fatalf("read schema %s: %v", filename, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal schema %s: %v", filename, err)
	}
	return doc
}

func resolveSchemaRef(root, node map[string]any) map[string]any {
	ref, ok := node["$ref"].(string)
	if !ok {
		return node
	}
	if strings.HasPrefix(ref, "#/$defs/") {
		defName := strings.TrimPrefix(ref, "#/$defs/")
		defs, _ := root["$defs"].(map[string]any)
		if target, ok := defs[defName].(map[string]any); ok {
			return target
		}
	}
	return node
}

func jsonFieldName(f reflect.StructField) (string, bool) {
	if !f.IsExported() {
		return "", false
	}
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false
	}
	name := strings.Split(tag, ",")[0]
	if name == "" {
		return f.Name, true
	}
	return name, true
}

func derefType(rt reflect.Type) reflect.Type {
	for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
		rt = rt.Elem()
	}
	return rt
}

func assertStructMatchesSchema(t *testing.T, path string, rt reflect.Type, root, node map[string]any) {
	t.Helper()
	node = resolveSchemaRef(root, node)
	rt = derefType(rt)
	if rt.Kind() != reflect.Struct {
		return
	}
	props, ok := node["properties"].(map[string]any)
	if !ok {
		return
	}

	goFields := map[string]reflect.Type{}
	for i := range rt.NumField() {
		f := rt.Field(i)
		name, ok := jsonFieldName(f)
		if !ok {
			continue
		}
		goFields[name] = f.Type
	}

	for name := range goFields {
		if _, ok := props[name]; !ok {
			t.Errorf("%s: Go struct %s has json field %q missing from schema", path, rt.Name(), name)
		}
	}
	for name := range props {
		if _, ok := goFields[name]; !ok {
			t.Errorf("%s: schema has property %q missing from Go struct %s", path, name, rt.Name())
		}
	}

	for name, ft := range goFields {
		propRaw, ok := props[name]
		if !ok {
			continue
		}
		prop, ok := propRaw.(map[string]any)
		if !ok {
			continue
		}
		ftDeref := derefType(ft)
		if items, ok := prop["items"].(map[string]any); ok && (ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array) {
			assertStructMatchesSchema(t, path+"."+name+"[]", ft.Elem(), root, items)
		} else if ftDeref.Kind() == reflect.Struct {
			assertStructMatchesSchema(t, path+"."+name, ftDeref, root, prop)
		}
	}
}

func TestGoStructsMatchJSONSchemas(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		typ    reflect.Type
	}{
		{"manifest", "chunk-manifest.schema.json", reflect.TypeFor[manifest.Manifest]()},
		{"llm-input", "llm-input.schema.json", reflect.TypeFor[manifest.LLMInput]()},
		{"llm-batch", "llm-batch.schema.json", reflect.TypeFor[manifest.LLMBatchFile]()},
		{"batch-summary", "batch-summary.schema.json", reflect.TypeFor[tour.BatchSummary]()},
		{"tour", "tour-output.schema.json", reflect.TypeFor[tour.Tour]()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := loadSchemaObject(t, tc.schema)
			assertStructMatchesSchema(t, tc.name, tc.typ, doc, doc)
		})
	}
}

func parseTSInterfaces(t *testing.T, tsPath string) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile(tsPath)
	if err != nil {
		t.Fatalf("read %s: %v", tsPath, err)
	}
	ifaceRe := regexp.MustCompile(`(?m)^export interface (\w+)\s*\{`)
	fieldRe := regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z0-9_]*)\??\s*:`)

	lines := strings.Split(string(raw), "\n")
	out := map[string][]string{}
	current := ""
	depth := 0
	for _, line := range lines {
		if current == "" {
			if m := ifaceRe.FindStringSubmatch(line); m != nil {
				current = m[1]
				depth = strings.Count(line, "{") - strings.Count(line, "}")
			}
			continue
		}
		if depth == 1 {
			if m := fieldRe.FindStringSubmatch(line); m != nil {
				out[current] = append(out[current], m[1])
			}
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
		if depth <= 0 {
			current = ""
			depth = 0
		}
	}
	return out
}

func TestTypeScriptReportTypesMatchGoStructs(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path")
	}
	tsPath := filepath.Join(filepath.Dir(thisFile), "..", "..", "web", "src", "types", "report.ts")
	tsIfaces := parseTSInterfaces(t, tsPath)

	mappings := []struct {
		iface string
		typ   reflect.Type
	}{
		{"SourceLocation", reflect.TypeFor[manifest.SourceLocation]()},
		{"ChunkLocation", reflect.TypeFor[manifest.ChunkLocation]()},
		{"DiffLine", reflect.TypeFor[manifest.DiffLine]()},
		{"DiffHunk", reflect.TypeFor[manifest.DiffHunk]()},
		{"Chunk", reflect.TypeFor[manifest.Chunk]()},
		{"FileSummary", reflect.TypeFor[manifest.FileSummary]()},
		{"ManifestStats", reflect.TypeFor[manifest.Stats]()},
		{"Manifest", reflect.TypeFor[manifest.Manifest]()},
		{"Section", reflect.TypeFor[tour.Section]()},
		{"Risk", reflect.TypeFor[tour.Risk]()},
		{"Question", reflect.TypeFor[tour.Question]()},
		{"Tour", reflect.TypeFor[tour.Tour]()},
		{"FreshnessReport", reflect.TypeFor[manifest.FreshnessReport]()},
		{"ReportPayload", reflect.TypeFor[report.Payload]()},
	}

	for _, m := range mappings {
		t.Run(m.iface, func(t *testing.T) {
			tsFields, ok := tsIfaces[m.iface]
			if !ok {
				t.Fatalf("missing TypeScript interface %q in %s", m.iface, tsPath)
			}
			var goFields []string
			for i := range m.typ.NumField() {
				name, ok := jsonFieldName(m.typ.Field(i))
				if ok {
					goFields = append(goFields, name)
				}
			}
			slices.Sort(tsFields)
			slices.Sort(goFields)
			if !slices.Equal(tsFields, goFields) {
				t.Errorf("interface %s mismatch:\n  TS: %v\n  Go: %v", m.iface, tsFields, goFields)
			}
		})
	}
}
