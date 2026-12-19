package tour

import (
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func sampleManifest() manifest.Manifest {
	return manifest.Manifest{
		SchemaVersion: "1.0",
		Chunks: []manifest.Chunk{
			{ID: "c_0001", Path: "a.go", Language: "go", Kind: "function", ChangeType: "modified", MappingStatus: manifest.MappingExact},
			{ID: "c_0002", Path: "b.ts", Language: "typescript", Kind: "function", ChangeType: "added", MappingStatus: manifest.MappingExact},
		},
	}
}

func TestValidateValidTour(t *testing.T) {
	raw := []byte(`{
		"schema_version": "1.0",
		"overview": "Adds helper and updates main logic.",
		"sections": [
			{"section_id": "s_001", "title": "Core", "summary": "Main change", "chunk_ids": ["c_0002", "c_0001"], "confidence": "high"}
		],
		"risks": [
			{"risk_id": "r_001", "severity": "medium", "category": "compatibility", "title": "Check callers", "description": "Signature shifted", "chunk_ids": ["c_0001"], "suggested_check": "Verify callers", "confidence": "medium"}
		],
		"questions": []
	}`)

	tr, errs, err := Validate(sampleManifest(), raw)
	if err != nil {
		t.Fatalf("expected valid tour, got err=%v errs=%v", err, errs)
	}
	if len(tr.Sections) != 1 || tr.Sections[0].ChunkIDs[0] != "c_0002" {
		t.Fatalf("unexpected tour: %+v", tr)
	}
}

func TestValidatePreservesTourOrderWithManifestMapping(t *testing.T) {
	m := manifest.Manifest{
		SchemaVersion: "1.0",
		Chunks: []manifest.Chunk{
			{
				ID:            "c_0001",
				Path:          "a.go",
				Language:      "go",
				Kind:          "function",
				ChangeType:    "modified",
				MappingStatus: manifest.MappingExact,
				Location: manifest.ChunkLocation{
					New: &manifest.SourceLocation{Path: "a.go", StartLine: 10, EndLine: 20},
				},
			},
			{
				ID:            "c_0002",
				Path:          "b.ts",
				Language:      "typescript",
				Kind:          "interface",
				ChangeType:    "added",
				MappingStatus: manifest.MappingExact,
				Location: manifest.ChunkLocation{
					New: &manifest.SourceLocation{Path: "b.ts", StartLine: 1, EndLine: 5},
				},
			},
		},
	}
	raw := []byte(`{
		"schema_version": "1.0",
		"overview": "Shows interface before caller.",
		"sections": [
			{"section_id": "s_001", "title": "Types first", "summary": "Read types before impl.", "chunk_ids": ["c_0002", "c_0001"], "confidence": "high"}
		],
		"risks": [],
		"questions": []
	}`)

	tr, errs, err := Validate(m, raw)
	if err != nil {
		t.Fatalf("expected valid tour, got err=%v errs=%v", err, errs)
	}
	// Tour reading order is preserved while authoritative locations remain in manifest.
	gotOrder := tr.Sections[0].ChunkIDs
	if len(gotOrder) != 2 || gotOrder[0] != "c_0002" || gotOrder[1] != "c_0001" {
		t.Fatalf("expected reordered chunk IDs [c_0002 c_0001], got %v", gotOrder)
	}
	byID := map[string]manifest.Chunk{}
	for _, c := range m.Chunks {
		byID[c.ID] = c
	}
	if byID[gotOrder[0]].Location.New == nil || byID[gotOrder[0]].Location.New.StartLine != 1 {
		t.Fatalf("expected c_0002 to map deterministically to line 1 in manifest: %+v", byID[gotOrder[0]])
	}
	if byID[gotOrder[1]].Location.New == nil || byID[gotOrder[1]].Location.New.StartLine != 10 {
		t.Fatalf("expected c_0001 to map deterministically to line 10 in manifest: %+v", byID[gotOrder[1]])
	}
}

func TestValidateRejectsAntiHallucinationCases(t *testing.T) {
	m := sampleManifest()
	cases := []struct {
		name    string
		json    string
		wantSub string
	}{
		{
			name:    "unknown chunk_id",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001","c_0002","c_9999"],"confidence":"high"}],"risks":[],"questions":[]}`,
			wantSub: "unknown chunk_id",
		},
		{
			name:    "missing chunk_id",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001"],"confidence":"high"}],"risks":[],"questions":[]}`,
			wantSub: "missing chunk_ids",
		},
		{
			name:    "duplicate chunk_id across sections",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001"],"confidence":"high"},{"section_id":"s_002","title":"t2","summary":"s2","chunk_ids":["c_0001","c_0002"],"confidence":"high"}],"risks":[],"questions":[]}`,
			wantSub: "assigned multiple times",
		},
		{
			name:    "risk without evidence",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001","c_0002"],"confidence":"high"}],"risks":[{"risk_id":"r_001","severity":"high","category":"security","title":"t","description":"d","chunk_ids":[],"suggested_check":"check","confidence":"low"}],"questions":[]}`,
			wantSub: "no valid evidence",
		},
		{
			name:    "disallowed line number field",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001","c_0002"],"confidence":"high","start_line":10}],"risks":[],"questions":[]}`,
			wantSub: "start_line",
		},
		{
			name:    "incomplete json",
			json:    `{"schema_version":"1.0","overview":"x"`,
			wantSub: "JSON syntax",
		},
		{
			name:    "top-level duplicate key",
			json:    `{"schema_version":"1.0","overview":"a","overview":"b","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001","c_0002"],"confidence":"high"}],"risks":[],"questions":[]}`,
			wantSub: "duplicate JSON key",
		},
		{
			name:    "nested duplicate key in sections[0]",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"a","title":"b","summary":"s","chunk_ids":["c_0001","c_0002"],"confidence":"high"}],"risks":[],"questions":[]}`,
			wantSub: "duplicate JSON key",
		},
		{
			name:    "trailing json content",
			json:    `{"schema_version":"1.0","overview":"x","sections":[{"section_id":"s_001","title":"t","summary":"s","chunk_ids":["c_0001","c_0002"],"confidence":"high"}],"risks":[],"questions":[]} {"extra":1}`,
			wantSub: "trailing content",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs, err := Validate(m, []byte(tc.json))
			if err == nil {
				t.Fatalf("expected error for case %q, got nil", tc.name)
			}
			joined := strings.Join(errs, " | ")
			if !strings.Contains(joined, tc.wantSub) {
				t.Errorf("expected error containing %q, got %q", tc.wantSub, joined)
			}
		})
	}
}

func TestValidateValidMultiSectionTour(t *testing.T) {
	raw := []byte(`{
		"schema_version": "1.0",
		"overview": "Splits changes into two sections.",
		"sections": [
			{"section_id": "s_001", "title": "First", "summary": "First change", "chunk_ids": ["c_0001"], "confidence": "high"},
			{"section_id": "s_002", "title": "Second", "summary": "Second change", "chunk_ids": ["c_0002"], "confidence": "medium"}
		],
		"risks": [],
		"questions": []
	}`)

	tr, errs, err := Validate(sampleManifest(), raw)
	if err != nil {
		t.Fatalf("expected valid multi-section tour, got err=%v errs=%v", err, errs)
	}
	if len(tr.Sections) != 2 {
		t.Fatalf("expected 2 sections, got %d", len(tr.Sections))
	}
}
