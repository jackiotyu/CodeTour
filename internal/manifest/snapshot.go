package manifest

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/codetour/codetour/internal/git"
)

// BuildSnapshot constructs a Snapshot from a git.Result.
func BuildSnapshot(res *git.Result) Snapshot {
	files := make([]git.FileFingerprint, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, f.Fingerprint)
	}
	slices.SortFunc(files, func(a, b git.FileFingerprint) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return Snapshot{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		RepoRoot:      res.RepoRoot,
		Branch:        res.Branch,
		Scope:         string(res.Scope),
		BaseRef:       res.BaseRef,
		BaseCommit:    res.BaseCommit,
		HeadCommit:    res.HeadCommit,
		Files:         files,
	}
}

// CheckFreshness verifies whether HEAD and every snapshotted file still match the repo.
func CheckFreshness(snap Snapshot) FreshnessReport {
	report := FreshnessReport{
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}

	curHead := git.HeadCommit(snap.RepoRoot)
	if curHead != snap.HeadCommit {
		report.IsStale = true
		report.Reasons = append(report.Reasons,
			fmt.Sprintf("HEAD commit changed from %q to %q", shortSHA(snap.HeadCommit), shortSHA(curHead)))
	}

	scope := git.Scope(snap.Scope)
	for _, fp := range snap.Files {
		cur, err := git.FingerprintFile(snap.RepoRoot, scope, fp.Path)
		if err != nil {
			report.IsStale = true
			report.ChangedFiles = append(report.ChangedFiles, fp.Path)
			report.Reasons = append(report.Reasons, fmt.Sprintf("cannot verify %s: %v", fp.Path, err))
			continue
		}
		if cur.Exists != fp.Exists || cur.Size != fp.Size || cur.SHA256 != fp.SHA256 {
			report.IsStale = true
			report.ChangedFiles = append(report.ChangedFiles, fp.Path)
			report.Reasons = append(report.Reasons, fmt.Sprintf("file changed since snapshot: %s", fp.Path))
		}
	}

	return report
}

func shortSHA(s string) string {
	if s == "" {
		return "(none)"
	}
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
