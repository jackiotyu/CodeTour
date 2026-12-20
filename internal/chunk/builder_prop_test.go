package chunk

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/codetour/codetour/internal/diff"
	"github.com/codetour/codetour/internal/git"
	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

func TestPropertyGoMethodsPreservedInNewAndDeletedFiles(t *testing.T) {
	goSrc := "package svc\n\ntype S struct{}\n\nfunc (s *S) Alpha() int {\n\treturn 1\n}\n\nfunc (s *S) Beta() int {\n\treturn 2\n}\n"
	addLines := []diff.Line{
		{Type: diff.LineAdded, NewLine: 1, Code: "package svc"},
		{Type: diff.LineAdded, NewLine: 2, Code: ""},
		{Type: diff.LineAdded, NewLine: 3, Code: "type S struct{}"},
		{Type: diff.LineAdded, NewLine: 4, Code: ""},
		{Type: diff.LineAdded, NewLine: 5, Code: "func (s *S) Alpha() int {"},
		{Type: diff.LineAdded, NewLine: 6, Code: "\treturn 1"},
		{Type: diff.LineAdded, NewLine: 7, Code: "}"},
		{Type: diff.LineAdded, NewLine: 8, Code: ""},
		{Type: diff.LineAdded, NewLine: 9, Code: "func (s *S) Beta() int {"},
		{Type: diff.LineAdded, NewLine: 10, Code: "\treturn 2"},
		{Type: diff.LineAdded, NewLine: 11, Code: "}"},
	}
	delLines := make([]diff.Line, len(addLines))
	for i, l := range addLines {
		delLines[i] = diff.Line{Type: diff.LineRemoved, OldLine: l.NewLine, Code: l.Code}
	}

	res := &git.Result{
		RepoRoot: "/tmp/repo",
		Branch:   "main",
		Scope:    git.ScopeWorktree,
		Files: []git.ChangedFile{
			{Path: "svc/new.go", ChangeType: "added", NewContent: []byte(goSrc), Hunks: []diff.Hunk{{NewStart: 1, NewCount: 11, Lines: addLines}}},
			{Path: "svc/old.go", OldPath: "svc/old.go", ChangeType: "deleted", OldContent: []byte(goSrc), Hunks: []diff.Hunk{{OldStart: 1, OldCount: 11, Lines: delLines}}},
		},
	}

	m := BuildManifest(res)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateManifest(raw); err != nil {
		t.Fatalf("generated manifest failed schema validation: %v", err)
	}

	for _, want := range []struct {
		path, sym string
		status    manifest.MappingStatus
		wantNew   bool
	}{
		{"svc/new.go", "S.Alpha", manifest.MappingExact, true},
		{"svc/new.go", "S.Beta", manifest.MappingExact, true},
		{"svc/old.go", "S.Alpha", manifest.MappingUnavailable, false},
		{"svc/old.go", "S.Beta", manifest.MappingUnavailable, false},
	} {
		found := false
		for _, c := range m.Chunks {
			if c.Path == want.path && c.Kind == "method" && c.Symbol == want.sym {
				found = true
				if c.MappingStatus != want.status {
					t.Fatalf("%s %s: status got %s, want %s", want.path, want.sym, c.MappingStatus, want.status)
				}
				if (c.Location.New != nil) != want.wantNew {
					t.Fatalf("%s %s: Location.New presence mismatch: %+v", want.path, want.sym, c.Location)
				}
			}
		}
		if !found {
			t.Fatalf("missing method chunk %s %s in chunks: %+v", want.path, want.sym, m.Chunks)
		}
	}
}

func TestPropertyMultiNodeDeletionWithContextSplitsCleanly(t *testing.T) {
	oldSrc := "package p\n\nfunc Keep() int {\n\treturn 0\n}\n\nfunc DropA() int {\n\treturn 1\n}\n\nfunc DropB() int {\n\treturn 2\n}\n"
	newSrc := "package p\n\nfunc Keep() int {\n\treturn 0\n}\n"
	h := diff.Hunk{
		OldStart: 3, OldCount: 11, NewStart: 3, NewCount: 3,
		Lines: []diff.Line{
			{Type: diff.LineContext, OldLine: 3, NewLine: 3, Code: "func Keep() int {"},
			{Type: diff.LineContext, OldLine: 4, NewLine: 4, Code: "\treturn 0"},
			{Type: diff.LineContext, OldLine: 5, NewLine: 5, Code: "}"},
			{Type: diff.LineRemoved, OldLine: 6, Code: ""},
			{Type: diff.LineRemoved, OldLine: 7, Code: "func DropA() int {"},
			{Type: diff.LineRemoved, OldLine: 8, Code: "\treturn 1"},
			{Type: diff.LineRemoved, OldLine: 9, Code: "}"},
			{Type: diff.LineRemoved, OldLine: 10, Code: ""},
			{Type: diff.LineRemoved, OldLine: 11, Code: "func DropB() int {"},
			{Type: diff.LineRemoved, OldLine: 12, Code: "\treturn 2"},
			{Type: diff.LineRemoved, OldLine: 13, Code: "}"},
		},
	}
	res := &git.Result{
		RepoRoot: "/tmp/repo",
		Branch:   "main",
		Scope:    git.ScopeWorktree,
		Files: []git.ChangedFile{
			{Path: "p/a.go", OldPath: "p/a.go", ChangeType: "modified", OldContent: []byte(oldSrc), NewContent: []byte(newSrc), Hunks: []diff.Hunk{h}},
		},
	}
	m := BuildManifest(res)
	foundA, foundB := false, false
	for i, c := range m.Chunks {
		if wantID := fmt.Sprintf("c_%04d", i+1); c.ID != wantID {
			t.Fatalf("chunk ID got %q, want %q", c.ID, wantID)
		}
		if c.Symbol == "DropA" && c.MappingStatus == manifest.MappingUnavailable && c.Location.New == nil {
			foundA = true
		}
		if c.Symbol == "DropB" && c.MappingStatus == manifest.MappingUnavailable && c.Location.New == nil {
			foundB = true
		}
	}
	if !foundA || !foundB {
		t.Fatalf("expected both DropA and DropB as unavailable deleted chunks; got %+v", m.Chunks)
	}
	if m.Stats.ExactChunks+m.Stats.FallbackChunks+m.Stats.UnavailableChunks != m.Stats.ChunksTotal {
		t.Fatalf("stats conservation violated: %+v", m.Stats)
	}
}
