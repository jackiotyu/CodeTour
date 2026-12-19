package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func initTestRepo(t *testing.T) string {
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
	writeFile(t, dir, "keep.go", "package main\n\nfunc keep() int {\n\treturn 1\n}\n")
	writeFile(t, dir, "remove.go", "package main\n\nfunc oldFunc() {}\n")
	writeFile(t, dir, "rename me.ts", "export function greet(name: string) {\n  return name;\n}\n")
	writeFile(t, dir, "multi.ts", "export function a() {\n  return 1;\n}\n\nexport function b() {\n  return 2;\n}\n\nexport function c() {\n  return 3;\n}\n\nexport function d() {\n  return 4;\n}\n")
	run("git", "add", ".")
	run("git", "commit", "-m", "initial")
	return dir
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectChangesWorktree(t *testing.T) {
	dir := initTestRepo(t)
	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command %v failed: %v\n%s", args, err, string(out))
		}
	}

	// Staged change
	writeFile(t, dir, "keep.go", "package main\n\nfunc keep() int {\n\treturn 2\n}\n")
	run("git", "add", "keep.go")

	// Unstaged multi-hunk change
	writeFile(t, dir, "multi.ts", "export function a() {\n  return 10;\n}\n\nexport function b() {\n  return 2;\n}\n\nexport function c() {\n  return 3;\n}\n\nexport function d() {\n  return 40;\n}\n")

	// Deleted file
	if err := os.Remove(filepath.Join(dir, "remove.go")); err != nil {
		t.Fatal(err)
	}

	// Renamed file with space in name
	run("git", "mv", "rename me.ts", "renamed file (v2).ts")

	// Untracked text file
	writeFile(t, dir, "new file.ts", "export const added = true;\n")

	// Binary untracked file
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := CollectChanges(dir, Options{Scope: ScopeWorktree})
	if err != nil {
		t.Fatalf("CollectChanges error: %v", err)
	}

	byPath := map[string]ChangedFile{}
	for _, f := range res.Files {
		byPath[f.Path] = f
	}

	for _, want := range []string{"keep.go", "multi.ts", "remove.go", "renamed file (v2).ts", "new file.ts", "bin.dat"} {
		if _, ok := byPath[want]; !ok {
			t.Errorf("missing expected changed file %q; got %v", want, byPath)
		}
	}

	if got := byPath["keep.go"].ChangeType; got != "modified" {
		t.Errorf("keep.go ChangeType=%q, want modified", got)
	}
	if len(byPath["multi.ts"].Hunks) != 2 {
		t.Errorf("multi.ts hunks=%d, want 2", len(byPath["multi.ts"].Hunks))
	}
	if got := byPath["remove.go"].ChangeType; got != "deleted" {
		t.Errorf("remove.go ChangeType=%q, want deleted", got)
	}
	if len(byPath["remove.go"].OldContent) == 0 {
		t.Errorf("remove.go should preserve OldContent")
	}
	if got := byPath["renamed file (v2).ts"].ChangeType; got != "renamed" {
		t.Errorf("renamed file ChangeType=%q, want renamed", got)
	}
	if !byPath["new file.ts"].IsUntracked || len(byPath["new file.ts"].Hunks) != 1 {
		t.Errorf("new file.ts should be untracked with 1 synthetic hunk: %+v", byPath["new file.ts"])
	}
	if !byPath["bin.dat"].IsBinary {
		t.Errorf("bin.dat should be marked binary")
	}
}

func TestCollectChangesStagedAndBase(t *testing.T) {
	dir := initTestRepo(t)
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

	// Tag initial as base
	run("git", "tag", "base-v0")

	// Commit a change
	writeFile(t, dir, "keep.go", "package main\n\nfunc keep() int {\n\treturn 42\n}\n")
	run("git", "add", "keep.go")
	run("git", "commit", "-m", "second")

	// Add staged change and unstaged change
	writeFile(t, dir, "staged.go", "package main\n\nfunc staged() {}\n")
	run("git", "add", "staged.go")
	writeFile(t, dir, "unstaged.go", "package main\n\nfunc unstaged() {}\n")

	staged, err := CollectChanges(dir, Options{Scope: ScopeStaged})
	if err != nil {
		t.Fatalf("staged CollectChanges error: %v", err)
	}
	if len(staged.Files) != 1 || staged.Files[0].Path != "staged.go" {
		t.Fatalf("expected only staged.go, got %+v", staged.Files)
	}

	base, err := CollectChanges(dir, Options{BaseRef: "base-v0"})
	if err != nil {
		t.Fatalf("base CollectChanges error: %v", err)
	}
	gotPaths := map[string]bool{}
	for _, f := range base.Files {
		gotPaths[f.Path] = true
	}
	for _, want := range []string{"keep.go", "staged.go", "unstaged.go"} {
		if !gotPaths[want] {
			t.Errorf("base scope missing %q; got %+v", want, gotPaths)
		}
	}
}

func TestSafeJoinPreventsEscape(t *testing.T) {
	dir := t.TempDir()
	if _, err := SafeJoin(dir, "../secret.txt"); err == nil {
		t.Fatal("expected error for path escape")
	}
	if _, err := SafeJoin(dir, "/etc/passwd"); err == nil {
		t.Fatal("expected error for absolute path")
	}
	if _, err := SafeJoin(dir, "ok/file.go"); err != nil {
		t.Fatalf("unexpected error for valid relative path: %v", err)
	}
}
