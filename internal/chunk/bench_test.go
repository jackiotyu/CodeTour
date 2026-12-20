package chunk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/codetour/codetour/internal/diff"
	"github.com/codetour/codetour/internal/git"
)

func makeLargeGitResult(numFiles, funcsPerFile int) *git.Result {
	files := make([]git.ChangedFile, 0, numFiles)
	for fi := range numFiles {
		isGo := fi%2 == 0
		var oldBuf, newBuf strings.Builder
		var hunks []diff.Hunk
		if isGo {
			oldBuf.WriteString("package bench\n\n")
			newBuf.WriteString("package bench\n\n")
			line := 3
			for fn := range funcsPerFile {
				oldFn := fmt.Sprintf("func Func%d(x int) int {\n\treturn x + %d\n}\n\n", fn, fn)
				newFn := fmt.Sprintf("func Func%d(x int) int {\n\treturn x + %d + 1\n}\n\n", fn, fn)
				oldBuf.WriteString(oldFn)
				newBuf.WriteString(newFn)
				if fn%2 == 0 {
					hunks = append(hunks, diff.Hunk{
						OldStart: line, OldCount: 3, NewStart: line, NewCount: 3,
						Lines: []diff.Line{
							{Type: diff.LineContext, OldLine: line, NewLine: line, Code: fmt.Sprintf("func Func%d(x int) int {", fn)},
							{Type: diff.LineRemoved, OldLine: line + 1, Code: fmt.Sprintf("\treturn x + %d", fn)},
							{Type: diff.LineAdded, NewLine: line + 1, Code: fmt.Sprintf("\treturn x + %d + 1", fn)},
							{Type: diff.LineContext, OldLine: line + 2, NewLine: line + 2, Code: "}"},
						},
					})
				}
				line += 4
			}
			files = append(files, git.ChangedFile{
				Path:       fmt.Sprintf("pkg/file_%03d.go", fi),
				OldPath:    fmt.Sprintf("pkg/file_%03d.go", fi),
				ChangeType: "modified",
				OldContent: []byte(oldBuf.String()),
				NewContent: []byte(newBuf.String()),
				Hunks:      hunks,
			})
		} else {
			line := 1
			for fn := range funcsPerFile {
				oldFn := fmt.Sprintf("export function func%d(x: number): number {\n  return x + %d;\n}\n\n", fn, fn)
				newFn := fmt.Sprintf("export function func%d(x: number): number {\n  return x + %d + 1;\n}\n\n", fn, fn)
				oldBuf.WriteString(oldFn)
				newBuf.WriteString(newFn)
				if fn%2 == 0 {
					hunks = append(hunks, diff.Hunk{
						OldStart: line, OldCount: 3, NewStart: line, NewCount: 3,
						Lines: []diff.Line{
							{Type: diff.LineContext, OldLine: line, NewLine: line, Code: fmt.Sprintf("export function func%d(x: number): number {", fn)},
							{Type: diff.LineRemoved, OldLine: line + 1, Code: fmt.Sprintf("  return x + %d;", fn)},
							{Type: diff.LineAdded, NewLine: line + 1, Code: fmt.Sprintf("  return x + %d + 1;", fn)},
							{Type: diff.LineContext, OldLine: line + 2, NewLine: line + 2, Code: "}"},
						},
					})
				}
				line += 4
			}
			files = append(files, git.ChangedFile{
				Path:       fmt.Sprintf("src/file_%03d.ts", fi),
				OldPath:    fmt.Sprintf("src/file_%03d.ts", fi),
				ChangeType: "modified",
				OldContent: []byte(oldBuf.String()),
				NewContent: []byte(newBuf.String()),
				Hunks:      hunks,
			})
		}
	}
	return &git.Result{
		RepoRoot: "/tmp/bench",
		Branch:   "main",
		Scope:    git.ScopeWorktree,
		Files:    files,
	}
}

func BenchmarkBuildManifestLargeDiff(b *testing.B) {
	res := makeLargeGitResult(80, 40)
	b.ResetTimer()
	for range b.N {
		m := BuildManifest(res)
		if len(m.Chunks) == 0 {
			b.Fatal("expected non-empty chunks")
		}
	}
}
