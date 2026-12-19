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
	"github.com/codetour/codetour/internal/tour"
)

func initTestRepo(t *testing.T, files map[string]string) string {
	t.Helper()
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
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("git", "add", ".")
	run("git", "commit", "-m", "init")
	return dir
}

func writeValidBatchSummaries(t *testing.T, outDir string, llm manifest.LLMInput) {
	t.Helper()
	for _, b := range llm.Batching.Batches {
		chunks := make([]tour.BatchChunkSummary, 0, len(b.ChunkIDs))
		for _, id := range b.ChunkIDs {
			links := []tour.InferredLink{}
			if len(llm.Batching.Batches) > 1 && b.BatchIndex == 1 && id == b.ChunkIDs[0] {
				links = append(links, tour.InferredLink{
					TargetChunkID: llm.Batching.Batches[1].ChunkIDs[0],
					Relation:      "Cross-batch related change inferred from naming",
					Basis:         tour.InferredBasis,
					Confidence:    "low",
				})
			}
			chunks = append(chunks, tour.BatchChunkSummary{
				ChunkID:               id,
				ChangeIntent:          "Update behavior",
				BehaviorChange:        "Modified output",
				PotentialRisks:        []tour.BatchChunkRisk{},
				ReviewFocus:           []string{"Check edge cases"},
				RelatedChunksInferred: links,
				Uncertainties:         []string{},
			})
		}
		s := tour.BatchSummary{
			SchemaVersion: "1.0",
			BatchIndex:    b.BatchIndex,
			TotalBatches:  llm.Batching.TotalBatches,
			Status:        tour.BatchStatusCompleted,
			Chunks:        chunks,
		}
		data, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(outDir, filepath.FromSlash(b.SummaryFile))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeAllChunksTour(t *testing.T, outDir string, m manifest.Manifest) string {
	t.Helper()
	ids := make([]string, 0, len(m.Chunks))
	for _, c := range m.Chunks {
		ids = append(ids, c.ID)
	}
	tr := tour.Tour{
		SchemaVersion: "1.0",
		Overview:      "Updates across files.",
		Sections: []tour.Section{
			{
				ID:         "s_001",
				Title:      "Changes",
				Summary:    "Grouped review section.",
				ChunkIDs:   ids,
				Confidence: "high",
			},
		},
		Risks:     []tour.Risk{},
		Questions: []tour.Question{},
	}
	tb, err := json.MarshalIndent(tr, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	tourPath := filepath.Join(outDir, "tour.json")
	if err := os.WriteFile(tourPath, tb, 0o644); err != nil {
		t.Fatal(err)
	}
	return tourPath
}

func TestEndToEndCLIAndStaleSnapshotDetection(t *testing.T) {
	dir := initTestRepo(t, map[string]string{
		"main.go": "package main\n\nfunc Hello() string {\n\treturn \"hi\"\n}\n",
	})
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

	// Verify single mode and no line numbers or batches directory
	llmRaw, err := os.ReadFile(filepath.Join(outDir, "llm-input.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"start_line"`, `"end_line"`, `"old_line"`, `"new_line"`} {
		if strings.Contains(string(llmRaw), forbidden) {
			t.Fatalf("llm-input.json must not contain %s", forbidden)
		}
	}
	var llm manifest.LLMInput
	if err := json.Unmarshal(llmRaw, &llm); err != nil {
		t.Fatal(err)
	}
	if llm.Mode != manifest.LLMModeSingle {
		t.Fatalf("expected single mode, got %q", llm.Mode)
	}
	if _, err := os.Stat(filepath.Join(outDir, "batches")); !os.IsNotExist(err) {
		t.Fatalf("expected no batches directory in single mode, got err=%v", err)
	}

	mBytes, err := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest.Manifest
	if err := json.Unmarshal(mBytes, &m); err != nil {
		t.Fatal(err)
	}
	tourPath := writeAllChunksTour(t, outDir, m)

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

func TestLargeDiffTwoStageWorkflowEndToEnd(t *testing.T) {
	dir := initTestRepo(t, map[string]string{
		"a.go": "package main\n\nfunc A() string { return \"old_a\" }\n",
		"b.go": "package main\n\nfunc B() string { return \"old_b\" }\n",
		"c.go": "package main\n\nfunc C() string { return \"old_c\" }\n",
	})
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n\nfunc A() string { return \"SENTINEL_A_VALUE\" }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.go"), []byte("package main\n\nfunc B() string { return \"SENTINEL_B_VALUE\" }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "c.go"), []byte("package main\n\nfunc C() string { return \"SENTINEL_C_VALUE\" }\n"), 0o644)

	outDir := filepath.Join(t.TempDir(), "current")
	var stdout, stderr bytes.Buffer

	code := Run([]string{"prepare", "--repo", dir, "--out", outDir, "--scope", "worktree", "--batch-size", "1"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("prepare failed (%d): %s", code, stderr.String())
	}

	llmRaw, err := os.ReadFile(filepath.Join(outDir, "llm-input.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"chunks"`, `"diff_excerpt"`, `"start_line"`, "SENTINEL_A_VALUE", "SENTINEL_B_VALUE", "SENTINEL_C_VALUE"} {
		if strings.Contains(string(llmRaw), forbidden) {
			t.Fatalf("batched llm-input.json must not contain %s", forbidden)
		}
	}

	var llm manifest.LLMInput
	if err := json.Unmarshal(llmRaw, &llm); err != nil {
		t.Fatal(err)
	}
	if llm.Mode != manifest.LLMModeBatched || llm.Batching.TotalBatches < 3 {
		t.Fatalf("expected batched mode with >=3 batches, got mode=%s total=%d", llm.Mode, llm.Batching.TotalBatches)
	}

	mBytes, err := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest.Manifest
	if err := json.Unmarshal(mBytes, &m); err != nil {
		t.Fatal(err)
	}

	// Stage 1: write and validate batch summaries.
	writeValidBatchSummaries(t, outDir, llm)
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"validate", "--manifest", filepath.Join(outDir, "manifest.json"), "--batches-only"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("batches-only validate failed (%d): %s", code, stderr.String())
	}

	// Stage 2: write cross-batch tour, validate with snapshot, render report.
	tourPath := writeAllChunksTour(t, outDir, m)
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{
		"validate",
		"--manifest", filepath.Join(outDir, "manifest.json"),
		"--tour", tourPath,
		"--snapshot", filepath.Join(outDir, "snapshot.json"),
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("full validate failed (%d): %s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"render", "--input", outDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("render failed (%d): %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, "report.html")); err != nil {
		t.Fatalf("expected report.html to exist: %v", err)
	}

	// Re-preparing with a large batch size must clean stale batches/ and batch-summaries/.
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"prepare", "--repo", dir, "--out", outDir, "--scope", "worktree", "--batch-size", "25"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("second prepare failed (%d): %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, "batches")); !os.IsNotExist(err) {
		t.Fatalf("expected stale batches dir to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "batch-summaries")); !os.IsNotExist(err) {
		t.Fatalf("expected stale batch-summaries dir to be removed, got err=%v", err)
	}
}

func TestFailedOrMissingBatchPreventsReportGeneration(t *testing.T) {
	dir := initTestRepo(t, map[string]string{
		"a.go": "package main\n\nfunc A() int { return 1 }\n",
		"b.go": "package main\n\nfunc B() int { return 2 }\n",
	})
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n\nfunc A() int { return 10 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.go"), []byte("package main\n\nfunc B() int { return 20 }\n"), 0o644)

	outDir := filepath.Join(dir, ".codetour", "current")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"prepare", "--repo", dir, "--out", outDir, "--scope", "worktree", "--batch-size", "1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("prepare failed (%d): %s", code, stderr.String())
	}

	var m manifest.Manifest
	mb, _ := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	_ = json.Unmarshal(mb, &m)
	var llm manifest.LLMInput
	lb, _ := os.ReadFile(filepath.Join(outDir, "llm-input.json"))
	_ = json.Unmarshal(lb, &llm)

	tourPath := writeAllChunksTour(t, outDir, m)
	writeValidBatchSummaries(t, outDir, llm)

	// Subcase 1: missing batch 2 summary
	b2Summary := filepath.Join(outDir, filepath.FromSlash(llm.Batching.Batches[1].SummaryFile))
	if err := os.Remove(b2Summary); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"validate", "--manifest", filepath.Join(outDir, "manifest.json"), "--tour", tourPath}, &stdout, &stderr); code == 0 {
		t.Fatal("expected validate to fail when batch summary is missing")
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"render", "--input", outDir}, &stdout, &stderr); code == 0 {
		t.Fatal("expected render to fail when batch summary is missing")
	}
	if _, err := os.Stat(filepath.Join(outDir, "report.html")); !os.IsNotExist(err) {
		t.Fatalf("report.html must not exist when batch summary is missing")
	}

	// Subcase 2: failed batch 2 summary
	failed := tour.BatchSummary{
		SchemaVersion: "1.0",
		BatchIndex:    2,
		TotalBatches:  llm.Batching.TotalBatches,
		Status:        tour.BatchStatusFailed,
		Error:         "simulated batch analysis failure",
		Chunks:        []tour.BatchChunkSummary{},
	}
	fb, _ := json.MarshalIndent(failed, "", "  ")
	if err := os.WriteFile(b2Summary, fb, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"validate", "--manifest", filepath.Join(outDir, "manifest.json"), "--tour", tourPath}, &stdout, &stderr); code == 0 {
		t.Fatal("expected validate to fail when batch summary status is failed")
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"render", "--input", outDir}, &stdout, &stderr); code == 0 {
		t.Fatal("expected render to fail when batch summary status is failed")
	}
	if _, err := os.Stat(filepath.Join(outDir, "report.html")); !os.IsNotExist(err) {
		t.Fatalf("report.html must not exist when batch summary failed")
	}
}

func TestLargeDiffDetectsStaleSnapshotDuringAnalysis(t *testing.T) {
	dir := initTestRepo(t, map[string]string{
		"a.go": "package main\n\nfunc A() int { return 1 }\n",
		"b.go": "package main\n\nfunc B() int { return 2 }\n",
	})
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n\nfunc A() int { return 10 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.go"), []byte("package main\n\nfunc B() int { return 20 }\n"), 0o644)

	outDir := filepath.Join(dir, ".codetour", "current")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"prepare", "--repo", dir, "--out", outDir, "--scope", "worktree", "--batch-size", "1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("prepare failed (%d): %s", code, stderr.String())
	}

	var m manifest.Manifest
	mb, _ := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	_ = json.Unmarshal(mb, &m)
	var llm manifest.LLMInput
	lb, _ := os.ReadFile(filepath.Join(outDir, "llm-input.json"))
	_ = json.Unmarshal(lb, &llm)

	writeValidBatchSummaries(t, outDir, llm)
	tourPath := writeAllChunksTour(t, outDir, m)

	// Simulate source modification during analysis.
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n\nfunc A() int { return 999 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{
		"validate",
		"--manifest", filepath.Join(outDir, "manifest.json"),
		"--tour", tourPath,
		"--snapshot", filepath.Join(outDir, "snapshot.json"),
	}, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "stale") {
		t.Fatalf("expected validate to detect stale snapshot, code=%d stderr=%s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"render", "--input", outDir}, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "stale") {
		t.Fatalf("expected render to detect stale snapshot, code=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, "report.html")); !os.IsNotExist(err) {
		t.Fatalf("report.html must not exist when snapshot is stale")
	}
}
