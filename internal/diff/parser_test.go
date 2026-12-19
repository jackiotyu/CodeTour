package diff

import "testing"

func TestParseMultiHunkAndSpecialPaths(t *testing.T) {
	raw := `diff --git a/src/my file (v2).ts b/src/my file (v2).ts
index 1111111..2222222 100644
--- a/src/my file (v2).ts
+++ b/src/my file (v2).ts
@@ -1,3 +1,4 @@
 import { a } from "a";
+import { b } from "b";
 
 export function greet(name: string) {
@@ -10 +11,2 @@ export function greet(name: string) {
-  return "hi " + name;
+  const clean = name.trim();
+  return "hi " + clean;
\ No newline at end of file
`

	files, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	f := files[0]
	if f.NewPath != "src/my file (v2).ts" || f.OldPath != "src/my file (v2).ts" {
		t.Fatalf("unexpected paths: old=%q new=%q", f.OldPath, f.NewPath)
	}
	if len(f.Hunks) != 2 {
		t.Fatalf("expected 2 hunks, got %d", len(f.Hunks))
	}

	h1 := f.Hunks[0]
	if h1.OldStart != 1 || h1.OldCount != 3 || h1.NewStart != 1 || h1.NewCount != 4 {
		t.Fatalf("unexpected h1 range: %+v", h1)
	}
	if len(h1.Lines) != 4 {
		t.Fatalf("expected 4 lines in h1, got %d", len(h1.Lines))
	}
	if h1.Lines[1].Type != LineAdded || h1.Lines[1].NewLine != 2 || h1.Lines[1].OldLine != 0 {
		t.Fatalf("unexpected added line: %+v", h1.Lines[1])
	}

	h2 := f.Hunks[1]
	if h2.OldStart != 10 || h2.OldCount != 1 || h2.NewStart != 11 || h2.NewCount != 2 {
		t.Fatalf("unexpected h2 range: %+v", h2)
	}
	if len(h2.Lines) != 3 {
		t.Fatalf("expected 3 lines in h2 (no-newline marker skipped), got %d", len(h2.Lines))
	}
	if h2.Lines[0].Type != LineRemoved || h2.Lines[0].OldLine != 10 {
		t.Fatalf("unexpected removed line: %+v", h2.Lines[0])
	}
	if h2.Lines[2].Type != LineAdded || h2.Lines[2].NewLine != 12 {
		t.Fatalf("unexpected second added line: %+v", h2.Lines[2])
	}
}

func TestParseRenameAndBinaryAndDelete(t *testing.T) {
	raw := `diff --git a/old name.go b/new name.go
similarity index 100%
rename from old name.go
rename to new name.go
diff --git a/assets/logo.png b/assets/logo.png
new file mode 100644
index 0000000..1234567
Binary files /dev/null and b/assets/logo.png differ
diff --git a/dead.go b/dead.go
deleted file mode 100644
index 1234567..0000000
--- a/dead.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package dead
-func Gone() {}
`

	files, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("expected 3 files, got %d", len(files))
	}
	if files[0].ChangeType != "renamed" || files[0].OldPath != "old name.go" || files[0].NewPath != "new name.go" {
		t.Fatalf("unexpected rename: %+v", files[0])
	}
	if !files[1].IsBinary || files[1].ChangeType != "added" {
		t.Fatalf("unexpected binary: %+v", files[1])
	}
	if files[2].ChangeType != "deleted" || files[2].OldPath != "dead.go" || files[2].NewPath != "" {
		t.Fatalf("unexpected delete: %+v", files[2])
	}
}
