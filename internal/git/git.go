package git

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/codetour/codetour/internal/diff"
)

const (
	// EmptyTreeSHA is git's well-known SHA-1 for an empty tree (used when HEAD is unborn).
	EmptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

	// MaxTextFileBytes limits file reading to avoid memory blowups on huge generated files.
	MaxTextFileBytes = 2 * 1024 * 1024

	binarySniffBytes = 8192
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

func resolveRepoRoot(repoRoot string) string {
	rootClean := filepath.Clean(repoRoot)
	if resolved, err := filepath.EvalSymlinks(rootClean); err == nil {
		return resolved
	}
	return rootClean
}

// SafeJoin joins relPath onto repoRoot and ensures the path never escapes repoRoot,
// including via symlinks on existing paths or parent ancestors of non-existent paths.
func SafeJoin(repoRoot, relPath string) (string, error) {
	return safeJoinResolved(resolveRepoRoot(repoRoot), relPath)
}

func safeJoinResolved(rootClean, relPath string) (string, error) {
	if filepath.IsAbs(relPath) {
		return "", fmt.Errorf("absolute path not allowed: %q", relPath)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes repository root: %q", relPath)
	}
	joined := filepath.Join(rootClean, cleanRel)

	// Walk up to the nearest existing ancestor so symlinked parent directories cannot escape.
	cur := joined
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			target := resolved
			for i := len(tail) - 1; i >= 0; i-- {
				target = filepath.Join(target, tail[i])
			}
			rel, relErr := filepath.Rel(rootClean, target)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("path escapes repository root via symlink: %q", relPath)
			}
			return target, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}

	rel, err := filepath.Rel(rootClean, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes repository root via symlink: %q", relPath)
	}
	return joined, nil
}

// blobBatcher streams multiple git object lookups through a single `git cat-file --batch`
// subprocess, eliminating O(files) fork/exec overhead.
type blobBatcher struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	failed bool
}

type blobResult struct {
	data      []byte
	size      int64
	sha256    string
	oversized bool
	isBinary  bool
	ok        bool
}

func newBlobBatcher(repoRoot string) (*blobBatcher, error) {
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = repoRoot
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	return &blobBatcher{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 64*1024),
	}, nil
}

func (b *blobBatcher) Close() {
	if b == nil {
		return
	}
	_ = b.stdin.Close()
	_ = b.cmd.Wait()
}

func (b *blobBatcher) read(spec string, wantContent bool) blobResult {
	if b == nil || b.failed {
		return blobResult{}
	}
	if _, err := io.WriteString(b.stdin, spec+"\n"); err != nil {
		b.failed = true
		return blobResult{}
	}
	header, err := b.stdout.ReadString('\n')
	if err != nil {
		b.failed = true
		return blobResult{}
	}
	header = strings.TrimSuffix(header, "\n")
	if strings.HasSuffix(header, " missing") || strings.HasSuffix(header, " ambiguous") {
		return blobResult{}
	}
	parts := strings.SplitN(header, " ", 3)
	if len(parts) < 3 || parts[1] != "blob" {
		if len(parts) >= 3 {
			if sz, err := strconv.ParseInt(parts[2], 10, 64); err == nil && sz >= 0 {
				if _, err := io.CopyN(io.Discard, b.stdout, sz+1); err != nil {
					b.failed = true
				}
			}
		}
		return blobResult{}
	}
	size, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || size < 0 {
		b.failed = true
		return blobResult{}
	}

	if !wantContent || size > MaxTextFileBytes {
		h := sha256.New()
		sniffLen := min(size, int64(binarySniffBytes))
		var head []byte
		if sniffLen > 0 {
			head = make([]byte, sniffLen)
			if _, err := io.ReadFull(b.stdout, head); err != nil {
				b.failed = true
				return blobResult{}
			}
			h.Write(head)
		}
		if rem := size - sniffLen; rem > 0 {
			if _, err := io.CopyN(h, b.stdout, rem); err != nil {
				b.failed = true
				return blobResult{}
			}
		}
		if err := b.consumeTrailingLF(); err != nil {
			b.failed = true
			return blobResult{}
		}
		return blobResult{
			size:      size,
			sha256:    hex.EncodeToString(h.Sum(nil)),
			oversized: size > MaxTextFileBytes,
			isBinary:  isBinary(head),
			ok:        true,
		}
	}

	data := make([]byte, size)
	if size > 0 {
		if _, err := io.ReadFull(b.stdout, data); err != nil {
			b.failed = true
			return blobResult{}
		}
	}
	if err := b.consumeTrailingLF(); err != nil {
		b.failed = true
		return blobResult{}
	}
	sum := sha256.Sum256(data)
	return blobResult{
		data:     data,
		size:     size,
		sha256:   hex.EncodeToString(sum[:]),
		isBinary: isBinary(data),
		ok:       true,
	}
}

func (b *blobBatcher) consumeTrailingLF() error {
	ch, err := b.stdout.ReadByte()
	if err != nil {
		return err
	}
	if ch != '\n' {
		return fmt.Errorf("expected trailing LF from git cat-file --batch, got %q", ch)
	}
	return nil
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

	rootClean := resolveRepoRoot(repoRoot)
	head := HeadCommit(rootClean)
	compareRef := head
	if compareRef == "" {
		compareRef = EmptyTreeSHA
	}

	res := &Result{
		RepoRoot:   rootClean,
		Branch:     CurrentBranch(rootClean),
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
		baseCommit, err := ResolveRef(rootClean, opts.BaseRef)
		if err != nil {
			return nil, err
		}
		res.BaseRef = opts.BaseRef
		res.BaseCommit = baseCommit
		compareRef = baseCommit
		diffArgs = []string{"-c", "core.quotepath=false", "diff", "-M", "-U3", "--no-ext-diff", "--no-color", baseCommit}
		includeUntracked = true
	}

	rawDiff, err := runGit(rootClean, diffArgs...)
	if err != nil {
		return nil, fmt.Errorf("git diff failed: %w", err)
	}
	parsed, err := diff.Parse(rawDiff)
	if err != nil {
		return nil, fmt.Errorf("parse diff: %w", err)
	}

	var batcher *blobBatcher
	needsBatch := len(parsed) > 0 && (scope == ScopeStaged || compareRef != EmptyTreeSHA)
	if needsBatch {
		batcher, err = newBlobBatcher(rootClean)
		if err != nil {
			return nil, fmt.Errorf("start git cat-file --batch: %w", err)
		}
		defer batcher.Close()
	}

	seen := make(map[string]struct{}, len(parsed))
	res.Files = make([]ChangedFile, 0, len(parsed))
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

		if fd.ChangeType != "added" && fd.OldPath != "" && compareRef != EmptyTreeSHA && !fd.IsBinary {
			br := batcher.read(compareRef+":"+fd.OldPath, true)
			if br.ok {
				if br.oversized || br.isBinary {
					cf.Oversized = br.oversized
					cf.IsBinary = cf.IsBinary || br.isBinary
				} else {
					cf.OldContent = br.data
				}
			}
		}

		switch {
		case fd.ChangeType == "deleted":
			cf.Fingerprint = FileFingerprint{Path: path, Exists: false}
		case scope == ScopeStaged:
			br := batcher.read(":"+path, !fd.IsBinary)
			if br.ok {
				cf.Fingerprint = FileFingerprint{Path: path, Exists: true, Size: br.size, SHA256: br.sha256}
				if !fd.IsBinary {
					if br.oversized || br.isBinary {
						cf.Oversized = br.oversized
						cf.IsBinary = cf.IsBinary || br.isBinary
					} else {
						cf.NewContent = br.data
					}
				}
			} else {
				cf.Fingerprint = FileFingerprint{Path: path, Exists: false}
			}
		default:
			fp, data, oversized, bin, err := readWorktreeFile(rootClean, path)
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
		untracked, err := listUntracked(rootClean)
		if err != nil {
			return nil, err
		}
		for _, rel := range untracked {
			if _, exists := seen[rel]; exists {
				continue
			}
			fp, data, oversized, bin, err := readWorktreeFile(rootClean, rel)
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

// FingerprintFiles computes current fingerprints for multiple files according to scope,
// using a single `git cat-file --batch` stream for staged scope and a single resolved repo root
// for worktree/base scopes.
func FingerprintFiles(repoRoot string, scope Scope, relPaths []string) ([]FileFingerprint, []error) {
	out := make([]FileFingerprint, len(relPaths))
	errs := make([]error, len(relPaths))
	if len(relPaths) == 0 {
		return out, errs
	}

	rootClean := resolveRepoRoot(repoRoot)
	if scope == ScopeStaged {
		batcher, err := newBlobBatcher(rootClean)
		if err != nil {
			for i := range errs {
				errs[i] = err
			}
			return out, errs
		}
		defer batcher.Close()
		for i, rel := range relPaths {
			br := batcher.read(":"+rel, false)
			if !br.ok {
				out[i] = FileFingerprint{Path: rel, Exists: false}
				continue
			}
			out[i] = FileFingerprint{Path: rel, Exists: true, Size: br.size, SHA256: br.sha256}
		}
		return out, errs
	}

	for i, rel := range relPaths {
		fp, err := fingerprintWorktreeFile(rootClean, rel)
		out[i] = fp
		errs[i] = err
	}
	return out, errs
}

// FingerprintFile computes the current fingerprint for a single file according to scope.
func FingerprintFile(repoRoot string, scope Scope, relPath string) (FileFingerprint, error) {
	fps, errs := FingerprintFiles(repoRoot, scope, []string{relPath})
	return fps[0], errs[0]
}

func fingerprintWorktreeFile(rootClean, relPath string) (FileFingerprint, error) {
	abs, err := safeJoinResolved(rootClean, relPath)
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
	var files []string
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			files = append(files, filepath.ToSlash(p))
		}
	}
	return files, nil
}

func readWorktreeFile(rootClean, relPath string) (fp FileFingerprint, data []byte, oversized bool, bin bool, err error) {
	abs, err := safeJoinResolved(rootClean, relPath)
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
		head := make([]byte, binarySniffBytes)
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		h.Write(head)
		if _, err := io.Copy(h, f); err != nil {
			return fp, nil, true, false, err
		}
		fp = FileFingerprint{Path: relPath, Exists: true, Size: info.Size(), SHA256: hex.EncodeToString(h.Sum(nil))}
		return fp, nil, true, isBinary(head), nil
	}

	content, err := os.ReadFile(abs)
	if err != nil {
		return fp, nil, false, false, err
	}
	sum := sha256.Sum256(content)
	fp = FileFingerprint{Path: relPath, Exists: true, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
	if isBinary(content) {
		return fp, nil, false, true, nil
	}
	return fp, content, false, false, nil
}

func isBinary(data []byte) bool {
	sample := data
	if len(sample) > binarySniffBytes {
		sample = sample[:binarySniffBytes]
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
		NewStart: 1,
		NewCount: len(lines),
		Lines:    make([]diff.Line, len(lines)),
	}
	for i, l := range lines {
		h.Lines[i] = diff.Line{Type: diff.LineAdded, NewLine: i + 1, Code: l}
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
