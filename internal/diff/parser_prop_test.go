package diff

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func TestPropertyParseDiffPathsAndBlankContextLines(t *testing.T) {
	// Regression: paths under b/ directory must never be stripped twice.
	raw := "diff --git a/b/main.go b/b/main.go\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/b/main.go\n" +
		"+++ b/b/main.go\n" +
		"@@ -1,3 +1,3 @@\n" +
		" package b\n" +
		"\n" + // blank context line without leading space
		"-var x = 1\n" +
		"+var x = 2\n"
	files, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(files) != 1 || files[0].OldPath != "b/main.go" || files[0].NewPath != "b/main.go" {
		t.Fatalf("b/ path corrupted: %+v", files)
	}
	if len(files[0].Hunks) != 1 || len(files[0].Hunks[0].Lines) != 4 {
		t.Fatalf("expected blank context line preserved (4 lines), got: %+v", files[0].Hunks)
	}
	if files[0].Hunks[0].Lines[2].OldLine != 3 || files[0].Hunks[0].Lines[3].NewLine != 3 {
		t.Fatalf("line numbers shifted after blank context line: %+v", files[0].Hunks[0].Lines)
	}

	// Regression: paths containing " b/" and spaces must parse cleanly.
	paths := []string{
		"dir/my b/file.go",
		"b/nested/a b/c.ts",
		"spaces in name/mod.tsx",
		"src/app.go",
	}
	rng := rand.New(rand.NewPCG(20261220, 4))
	for iter := range 100 {
		p := paths[rng.IntN(len(paths))]
		d := fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -1,1 +1,1 @@\n-old\n+new\n", p, p, p, p)
		got, err := Parse(d)
		if err != nil {
			t.Fatalf("iter %d: Parse(%q) failed: %v", iter, p, err)
		}
		if len(got) != 1 || got[0].OldPath != p || got[0].NewPath != p {
			t.Fatalf("iter %d: path mismatch for %q: got %+v", iter, p, got)
		}
	}
}
