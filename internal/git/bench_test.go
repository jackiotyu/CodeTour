package git

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setupLargeGitRepo(b *testing.B, numFiles int) (string, []string) {
	b.Helper()
	dir := b.TempDir()
	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Bench",
			"GIT_AUTHOR_EMAIL=bench@example.com",
			"GIT_COMMITTER_NAME=Bench",
			"GIT_COMMITTER_EMAIL=bench@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("command %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("git", "init", "-b", "main")
	paths := make([]string, 0, numFiles)
	for i := range numFiles {
		var rel, base string
		if i%2 == 0 {
			rel = fmt.Sprintf("pkg/mod_%03d.go", i)
			base = fmt.Sprintf("package pkg\n\nfunc Fn%d(x int) int {\n\treturn x + %d\n}\n", i, i)
		} else {
			rel = fmt.Sprintf("src/mod_%03d.ts", i)
			base = fmt.Sprintf("export function fn%d(x: number): number {\n  return x + %d;\n}\n", i, i)
		}
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(base), 0o644); err != nil {
			b.Fatal(err)
		}
		paths = append(paths, rel)
	}
	run("git", "add", ".")
	run("git", "commit", "-m", "init")

	for i, rel := range paths {
		var updated string
		if strings.HasSuffix(rel, ".go") {
			updated = fmt.Sprintf("package pkg\n\nfunc Fn%d(x int) int {\n\treturn x + %d + 1\n}\n", i, i)
		} else {
			updated = fmt.Sprintf("export function fn%d(x: number): number {\n  return x + %d + 1;\n}\n", i, i)
		}
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(updated), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	return dir, paths
}

func BenchmarkCollectChangesLargeDiffWorktree(b *testing.B) {
	dir, _ := setupLargeGitRepo(b, 150)
	b.ResetTimer()
	for range b.N {
		res, err := CollectChanges(dir, Options{Scope: ScopeWorktree})
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Files) != 150 {
			b.Fatalf("expected 150 files, got %d", len(res.Files))
		}
	}
}

func BenchmarkCollectChangesLargeDiffStaged(b *testing.B) {
	dir, _ := setupLargeGitRepo(b, 150)
	cmd := exec.Command("git", "add", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("git add failed: %v\n%s", err, string(out))
	}
	b.ResetTimer()
	for range b.N {
		res, err := CollectChanges(dir, Options{Scope: ScopeStaged})
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Files) != 150 {
			b.Fatalf("expected 150 files, got %d", len(res.Files))
		}
	}
}

func BenchmarkFingerprintFilesStaged(b *testing.B) {
	dir, paths := setupLargeGitRepo(b, 150)
	cmd := exec.Command("git", "add", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("git add failed: %v\n%s", err, string(out))
	}
	b.ResetTimer()
	for range b.N {
		fps, errs := FingerprintFiles(dir, ScopeStaged, paths)
		if len(fps) != len(paths) {
			b.Fatalf("expected %d fingerprints, got %d", len(paths), len(fps))
		}
		for i, err := range errs {
			if err != nil {
				b.Fatalf("file %s: %v", paths[i], err)
			}
		}
	}
}
