package git

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/codetour/codetour/internal/diff"
)

const (
	// EmptyTreeSHA is git's well-known SHA-1 for an empty tree (used when HEAD is unborn).
	EmptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

	// MaxTextFileBytes limits file reading to avoid memory blowups on huge generated files.
	MaxTextFileBytes = 2 * 1024 * 1024
)

// Scope selects which changes to compare.
type Scope string

const (
	ScopeWorktree Scope = "worktree"
	ScopeStaged   Scope = "staged"
	ScopeBase     Scope = "base"
)

// Options controls CollectChanges.
type Options struct {
	Scope   Scope
	BaseRef string
}

// FileFingerprint captures deterministic state of a file for stale-snapshot detection.
type FileFingerprint struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

// ChangedFile combines parsed diff data with file contents and snapshot metadata.
type ChangedFile struct {
	Path        string
	OldPath     string
	ChangeType  string // added, modified, deleted, renamed
	IsBinary    bool
	IsUntracked bool
	Oversized   bool
	OldContent  []byte
	NewContent  []byte
	Hunks       []diff.Hunk
	Fingerprint FileFingerprint
}

// Result holds repository metadata and all collected changed files.
type Result struct {
	RepoRoot   string
	Branch     string
	HeadCommit string
	BaseRef    string
	BaseCommit string
	Scope      Scope
	Files      []ChangedFile
}

// RepoRoot resolves the top-level directory of the git repository containing dir.
func RepoRoot(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git repository (or git failed): %w", err)
	}
	root := strings.TrimSpace(out)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return resolved, nil
	}
	return root, nil
}

// CurrentBranch returns the current branch name or empty string if detached/unborn.
func CurrentBranch(root string) string {
	out, err := runGit(root, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// HeadCommit returns HEAD commit SHA, or "" when the repository has no commits yet.
func HeadCommit(root string) string {
	out, err := runGit(root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ResolveRef resolves a git ref (branch, tag, commit, origin/main) to a commit SHA.
func ResolveRef(root, ref string) (string, error) {
	out, err := runGit(root, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve git ref %q: %w", ref, err)
	}
	return strings.TrimSpace(out), nil
}

// SafeJoin joins relPath onto repoRoot and ensures the path never escapes repoRoot.
func SafeJoin(repoRoot, relPath string) (string, error) {
	if filepath.IsAbs(relPath) {
		return "", fmt.Errorf("absolute path not allowed: %q", relPath)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes repository root: %q", relPath)
	}
	rootClean := filepath.Clean(repoRoot)
	if resolved, err := filepath.EvalSymlinks(rootClean); err == nil {
		rootClean = resolved
	}
	joined := filepath.Join(rootClean, cleanRel)
	if resolved, err := filepath.EvalSymlinks(joined); err == nil {
		joined = resolved
	}
	rel, err := filepath.Rel(rootClean, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes repository root via symlink: %q", relPath)
	}
	return joined, nil
}

// CollectChanges inspects git state and collects diffs, contents, and fingerprints.
func CollectChanges(repoRoot string, opts Options) (*Result, error) {
	scope := opts.Scope
	if opts.BaseRef != "" {
		scope = ScopeBase
	}
	if scope == "" {
		scope = ScopeWorktree
	}
	if scope != ScopeWorktree && scope != ScopeStaged && scope != ScopeBase {
		return nil, fmt.Errorf("unsupported scope %q (expected worktree, staged, or base)", scope)
	}

	head := HeadCommit(repoRoot)
	compareRef := head
	if compareRef == "" {
		compareRef = EmptyTreeSHA
	}

	res := &Result{
		RepoRoot:   repoRoot,
		Branch:     CurrentBranch(repoRoot),
		HeadCommit: head,
		Scope:      scope,
	}

	var diffArgs []string
	includeUntracked := false

	switch scope {
	case ScopeWorktree:
		diffArgs = []string{"-c", "core.quotepath=false", "diff", "-M", "-U3", "--no-ext-diff", "--no-color", compareRef}
		includeUntracked = true
	case ScopeStaged:
		diffArgs = []string{"-c", "core.quotepath=false", "diff", "--cached", "-M", "-U3", "--no-ext-diff", "--no-color", compareRef}
	case ScopeBase:
		baseCommit, err := ResolveRef(repoRoot, opts.BaseRef)
		if err != nil {
			return nil, err
		}
		res.BaseRef = opts.BaseRef
		res.BaseCommit = baseCommit
		compareRef = baseCommit
		// Compare base commit against the current working tree (includes committed + staged + unstaged).
		diffArgs = []string{"-c", "core.quotepath=false", "diff", "-M", "-U3", "--no-ext-diff", "--no-color", baseCommit}
		includeUntracked = true
	}

	rawDiff, err := runGit(repoRoot, diffArgs...)
	if err != nil {
		return nil, fmt.Errorf("git diff failed: %w", err)
	}

	parsed, err := diff.Parse(rawDiff)
	if err != nil {
		return nil, fmt.Errorf("parse diff: %w", err)
	}

	seen := make(map[string]struct{}, len(parsed))
	for _, fd := range parsed {
		path := fd.NewPath
		if path == "" {
			path = fd.OldPath
		}
		seen[path] = struct{}{}

		cf := ChangedFile{
			Path:       path,
			OldPath:    fd.OldPath,
			ChangeType: fd.ChangeType,
			IsBinary:   fd.IsBinary,
			Hunks:      fd.Hunks,
		}

		// Read old content from compareRef when file existed before.
		if fd.ChangeType != "added" && fd.OldPath != "" && compareRef != EmptyTreeSHA {
			if !fd.IsBinary {
				data, oversized, ok := readGitBlob(repoRoot, compareRef+":"+fd.OldPath)
				if ok {
					if oversized || isBinary(data) {
						cf.Oversized = oversized
						cf.IsBinary = cf.IsBinary || isBinary(data)
					} else {
						cf.OldContent = data
					}
				}
			}
		}

		// Read new content and fingerprint.
		switch {
		case fd.ChangeType == "deleted":
			cf.Fingerprint = FileFingerprint{Path: path, Exists: false}
		case scope == ScopeStaged:
			data, oversized, ok := readGitBlob(repoRoot, ":"+path)
			if ok {
				cf.Fingerprint = fingerprintBytes(path, data, true)
				if !fd.IsBinary {
					if oversized || isBinary(data) {
						cf.Oversized = oversized
						cf.IsBinary = cf.IsBinary || isBinary(data)
					} else {
						cf.NewContent = data
					}
				}
			} else {
				cf.Fingerprint = FileFingerprint{Path: path, Exists: false}
			}
		default:
			fp, data, oversized, bin, err := readWorktreeFile(repoRoot, path)
			if err != nil {
				return nil, fmt.Errorf("read %q: %w", path, err)
			}
			cf.Fingerprint = fp
			cf.Oversized = cf.Oversized || oversized
			cf.IsBinary = cf.IsBinary || bin
			if !cf.IsBinary && !cf.Oversized {
				cf.NewContent = data
			}
		}

		res.Files = append(res.Files, cf)
	}

	if includeUntracked {
		untracked, err := listUntracked(repoRoot)
		if err != nil {
			return nil, err
		}
		for _, rel := range untracked {
			if _, exists := seen[rel]; exists {
				continue
			}
			fp, data, oversized, bin, err := readWorktreeFile(repoRoot, rel)
			if err != nil {
				return nil, fmt.Errorf("read untracked %q: %w", rel, err)
			}
			cf := ChangedFile{
				Path:        rel,
				ChangeType:  "added",
				IsUntracked: true,
				IsBinary:    bin,
				Oversized:   oversized,
				Fingerprint: fp,
			}
			if !bin && !oversized {
				cf.NewContent = data
				cf.Hunks = syntheticAddedHunks(data)
			}
			res.Files = append(res.Files, cf)
		}
	}

	return res, nil
}

// FingerprintFile computes the current fingerprint for a file according to scope.
func FingerprintFile(repoRoot string, scope Scope, relPath string) (FileFingerprint, error) {
	if scope == ScopeStaged {
		data, _, ok := readGitBlob(repoRoot, ":"+relPath)
		if !ok {
			return FileFingerprint{Path: relPath, Exists: false}, nil
		}
		return fingerprintBytes(relPath, data, true), nil
	}
	abs, err := SafeJoin(repoRoot, relPath)
	if err != nil {
		return FileFingerprint{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileFingerprint{Path: relPath, Exists: false}, nil
		}
		return FileFingerprint{}, err
	}
	if info.IsDir() {
		return FileFingerprint{Path: relPath, Exists: false}, nil
	}
	f, err := os.Open(abs)
	if err != nil {
		return FileFingerprint{}, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return FileFingerprint{}, err
	}
	return FileFingerprint{
		Path:   relPath,
		Exists: true,
		Size:   info.Size(),
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

func listUntracked(repoRoot string) ([]string, error) {
	out, err := runGit(repoRoot, "-c", "core.quotepath=false", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files untracked failed: %w", err)
	}
	if out == "" {
		return nil, nil
	}
	parts := strings.Split(out, "\x00")
	var files []string
	for _, p := range parts {
		if p != "" {
			files = append(files, filepath.ToSlash(p))
		}
	}
	return files, nil
}

func readWorktreeFile(repoRoot, relPath string) (fp FileFingerprint, data []byte, oversized bool, bin bool, err error) {
	abs, err := SafeJoin(repoRoot, relPath)
	if err != nil {
		return fp, nil, false, false, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileFingerprint{Path: relPath, Exists: false}, nil, false, false, nil
		}
		return fp, nil, false, false, err
	}
	if info.IsDir() {
		return FileFingerprint{Path: relPath, Exists: false}, nil, false, false, nil
	}

	if info.Size() > MaxTextFileBytes {
		f, err := os.Open(abs)
		if err != nil {
			return fp, nil, true, false, err
		}
		defer f.Close()
		h := sha256.New()
		head := make([]byte, 8192)
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		h.Write(head)
		if _, err := io.Copy(h, f); err != nil {
			return fp, nil, true, false, err
		}
		fp = FileFingerprint{
			Path:   relPath,
			Exists: true,
			Size:   info.Size(),
			SHA256: hex.EncodeToString(h.Sum(nil)),
		}
		return fp, nil, true, isBinary(head), nil
	}

	content, err := os.ReadFile(abs)
	if err != nil {
		return fp, nil, false, false, err
	}
	fp = fingerprintBytes(relPath, content, true)
	if isBinary(content) {
		return fp, nil, false, true, nil
	}
	return fp, content, false, false, nil
}

func readGitBlob(repoRoot, spec string) (data []byte, oversized bool, ok bool) {
	cmd := exec.Command("git", "show", spec)
	cmd.Dir = repoRoot
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, false, false
	}
	b := stdout.Bytes()
	if len(b) > MaxTextFileBytes {
		return b, true, true
	}
	return b, false, true
}

func fingerprintBytes(relPath string, data []byte, exists bool) FileFingerprint {
	sum := sha256.Sum256(data)
	return FileFingerprint{
		Path:   relPath,
		Exists: exists,
		Size:   int64(len(data)),
		SHA256: hex.EncodeToString(sum[:]),
	}
}

func isBinary(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	return bytes.IndexByte(sample, 0) >= 0
}

func syntheticAddedHunks(data []byte) []diff.Hunk {
	if len(data) == 0 {
		return nil
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	h := diff.Hunk{
		Header:   fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines)),
		OldStart: 0,
		OldCount: 0,
		NewStart: 1,
		NewCount: len(lines),
		Lines:    make([]diff.Line, 0, len(lines)),
	}
	for i, l := range lines {
		h.Lines = append(h.Lines, diff.Line{
			Type:    diff.LineAdded,
			NewLine: i + 1,
			Code:    l,
		})
	}
	return []diff.Hunk{h}
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}
