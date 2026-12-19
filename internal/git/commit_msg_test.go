package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCommitMsgHook(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path")
	}
	hookPath := filepath.Join(filepath.Dir(thisFile), "..", "..", ".githooks", "commit-msg")
	if _, err := os.Stat(hookPath); err != nil {
		t.Fatalf("missing commit-msg hook at %s: %v", hookPath, err)
	}

	cases := []struct {
		name  string
		msg   string
		valid bool
	}{
		{name: "scoped feat", msg: "feat(chunk): split mixed hunks across deleted AST nodes\n", valid: true},
		{name: "breaking scoped", msg: "feat(schema)!: require batch_index in batched chunk_index\n", valid: true},
		{name: "unscoped docs", msg: "docs: add root AGENTS.md repository guidelines\n", valid: true},
		{name: "numeric start", msg: "fix(cli): 2-stage validation rejects missing summary\n", valid: true},
		{name: "merge commit", msg: "Merge branch 'main' into feature\n", valid: true},
		{name: "revert commit", msg: "Revert \"feat: something\"\n", valid: true},
		{name: "comments ignored", msg: "# comment line\n\nfix(tour): reject duplicate chunk_id\n", valid: true},
		{name: "missing type", msg: "Update files\n", valid: false},
		{name: "capitalized subject", msg: "fix: Capitalized summary\n", valid: false},
		{name: "trailing period", msg: "fix: trailing period.\n", valid: false},
		{name: "bad type", msg: "wip: bad type\n", valid: false},
		{name: "empty message", msg: "\n# only comments\n", valid: false},
	}

	tmpDir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msgPath := filepath.Join(tmpDir, "COMMIT_EDITMSG")
			if err := os.WriteFile(msgPath, []byte(tc.msg), 0o644); err != nil {
				t.Fatalf("write temp msg: %v", err)
			}
			cmd := exec.Command(hookPath, msgPath)
			out, err := cmd.CombinedOutput()
			if tc.valid && err != nil {
				t.Fatalf("expected valid commit message %q, got error %v: %s", tc.msg, err, out)
			}
			if !tc.valid && err == nil {
				t.Fatalf("expected invalid commit message %q to be rejected", tc.msg)
			}
		})
	}
}
