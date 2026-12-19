package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/manifest"
)

func TestEndToEndCLIAndStaleSnapshotDetection(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("git", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc Hello() string {\n\treturn \"hi\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", ".")
	run("git", "commit", "-m", "init")

	// Modify file
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, ".codetour", "current")
	var stdout, stderr bytes.Buffer

	// 1. prepare
	code := Run([]string{"prepare", "--repo", dir, "--out", outDir, "--scope", "worktree"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("prepare failed (%d): %s", code, stderr.String())
	}

	// Verify llm-input.json contains no line numbers
	llmRaw, err := os.ReadFile(filepath.Join(outDir, "llm-input.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"start_line"`, `"end_line"`, `"old_line"`, `"new_line"`} {
		if strings.Contains(string(llmRaw), forbidden) {
			t.Fatalf("llm-input.json must not contain %s", forbidden)
		}
	}

	// Read manifest to build a valid tour covering all chunks
	mBytes, err := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest.Manifest
	if err := json.Unmarshal(mBytes, &m); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(m.Chunks))
	for _, c := range m.Chunks {
		ids = append(ids, c.ID)
	}

	tourData := map[string]any{
		"schema_version": "1.0",
		"overview":       "Updates greeting string.",
		"sections": []map[string]any{
			{
				"section_id": "s_001",
				"title":      "Greeting",
				"summary":    "Changed return value.",
				"chunk_ids":  ids,
				"confidence": "high",
			},
		},
		"risks":     []any{},
		"questions": []any{},
	}
	tb, _ := json.MarshalIndent(tourData, "", "  ")
	tourPath := filepath.Join(outDir, "tour.json")
	if err := os.WriteFile(tourPath, tb, 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. validate
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"validate", "--manifest", filepath.Join(outDir, "manifest.json"), "--tour", tourPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("validate failed (%d): %s", code, stderr.String())
	}

	// 3. render (fresh)
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"render", "--input", outDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("render failed (%d): %s", code, stderr.String())
	}
	reportPath := filepath.Join(outDir, "report.html")
	if _, err := os.Stat(reportPath); err != nil {
		t.Fatalf("expected report.html to exist: %v", err)
	}

	// 4. modify source file -> render must detect stale snapshot and fail
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc Hello() string {\n\treturn \"changed again\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"render", "--input", outDir}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("expected render to fail on stale snapshot")
	}
	if !strings.Contains(stderr.String(), "stale") {
		t.Fatalf("expected stale message in stderr, got: %s", stderr.String())
	}
}
