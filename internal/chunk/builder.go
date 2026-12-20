package chunk

import (
	"cmp"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/codetour/codetour/internal/diff"
	"github.com/codetour/codetour/internal/git"
	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/parser"
	goparser "github.com/codetour/codetour/internal/parser/golang"
	tsparser "github.com/codetour/codetour/internal/parser/typescript"
)

type mergeKey struct {
	path      string
	kind      string
	symbol    string
	startLine int // 0 for merged imports
}

type symbolKey struct {
	kind   parser.NodeKind
	symbol string
}

// nodeIndex provides sorted AST nodes and O(1) symbol lookup for a single file version.
type nodeIndex struct {
	nodes    []parser.ASTNode
	bySymbol map[symbolKey]*parser.ASTNode
	hasError bool
	errMsg   string
	errRange [][2]int
}

func newNodeIndex(res parser.ParseResult) nodeIndex {
	idx := nodeIndex{
		hasError: res.HasError,
		errMsg:   res.ErrorMsg,
		errRange: res.ErrorRanges,
	}
	if len(res.Nodes) == 0 {
		return idx
	}
	nodes := slices.Clone(res.Nodes)
	slices.SortFunc(nodes, func(a, b parser.ASTNode) int {
		return cmp.Or(cmp.Compare(a.StartLine, b.StartLine), cmp.Compare(b.EndLine, a.EndLine))
	})
	bySym := make(map[symbolKey]*parser.ASTNode, len(nodes))
	for i := range nodes {
		if nodes[i].Symbol != "" {
			k := symbolKey{kind: nodes[i].Kind, symbol: nodes[i].Symbol}
			if _, exists := bySym[k]; !exists {
				bySym[k] = &nodes[i]
			}
		}
	}
	idx.nodes = nodes
	idx.bySymbol = bySym
	return idx
}

func (idx nodeIndex) overlapsError(start, end int) bool {
	for _, er := range idx.errRange {
		if start <= er[1] && end >= er[0] {
			return true
		}
	}
	return false
}

func (idx nodeIndex) findSameSymbol(kind parser.NodeKind, symbol string) *parser.ASTNode {
	if symbol == "" {
		return nil
	}
	return idx.bySymbol[symbolKey{kind: kind, symbol: symbol}]
}

// matchNode returns the innermost AST node overlapping [start, end], preferring methods over classes.
func (idx nodeIndex) matchNode(start, end int) *parser.ASTNode {
	var best *parser.ASTNode
	bestSpan := 0
	for i := range idx.nodes {
		n := &idx.nodes[i]
		if n.StartLine > end {
			break // nodes are sorted by StartLine
		}
		if n.EndLine < start {
			continue
		}
		span := n.EndLine - n.StartLine
		if best == nil {
			best, bestSpan = n, span
			continue
		}
		if n.Kind == parser.KindMethod && best.Kind == parser.KindClass {
			best, bestSpan = n, span
			continue
		}
		if n.Kind == parser.KindClass && best.Kind == parser.KindMethod {
			continue
		}
		if span < bestSpan {
			best, bestSpan = n, span
		}
	}
	return best
}

// BuildManifest deterministically parses changed files and builds a complete Chunk Manifest.
func BuildManifest(res *git.Result) manifest.Manifest {
	m := manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Repository: manifest.RepositoryInfo{
			Branch:     res.Branch,
			Scope:      string(res.Scope),
			BaseRef:    res.BaseRef,
			BaseCommit: res.BaseCommit,
			HeadCommit: res.HeadCommit,
			Languages:  []string{},
		},
		Files:  make([]manifest.FileSummary, len(res.Files)),
		Chunks: make([]manifest.Chunk, 0),
	}

	type fileResult struct {
		summary manifest.FileSummary
		chunks  []manifest.Chunk
		lang    string
		isBin   bool
		astSupp bool
	}

	results := make([]fileResult, len(res.Files))
	processFile := func(i int) {
		cf := res.Files[i]
		lang := parser.DetectLanguage(cf.Path)
		astSupported := parser.IsASTSupported(lang)
		fs := manifest.FileSummary{
			Path:         cf.Path,
			OldPath:      cf.OldPath,
			Language:     lang,
			ChangeType:   cf.ChangeType,
			IsBinary:     cf.IsBinary,
			IsUntracked:  cf.IsUntracked,
			ASTSupported: astSupported,
			Oversized:    cf.Oversized,
		}

		var fileChunks []manifest.Chunk
		switch {
		case cf.IsBinary || cf.Oversized:
			reason := "binary file cannot be semantically parsed"
			if cf.Oversized {
				reason = "file exceeds max text analysis size limit"
			}
			fileChunks = []manifest.Chunk{{
				Path: cf.Path, OldPath: cf.OldPath, Language: lang,
				Kind: string(parser.KindFile), ChangeType: cf.ChangeType,
				MappingStatus: manifest.MappingUnavailable, MappingReason: reason,
				IsBinary: cf.IsBinary, Truncated: cf.Oversized,
				Location: fileFallbackLocation(cf), DiffHunks: []manifest.DiffHunk{},
			}}
		case len(cf.Hunks) == 0:
			status := manifest.MappingFallback
			if cf.ChangeType == "deleted" {
				status = manifest.MappingUnavailable
			}
			fileChunks = []manifest.Chunk{{
				Path: cf.Path, OldPath: cf.OldPath, Language: lang,
				Kind: string(parser.KindFile), ChangeType: cf.ChangeType,
				MappingStatus: status, MappingReason: "no diff hunks (e.g. rename-only or empty file)",
				Location: fileFallbackLocation(cf), DiffHunks: []manifest.DiffHunk{},
			}}
		default:
			var newIdx, oldIdx nodeIndex
			if astSupported {
				if len(cf.NewContent) > 0 {
					newIdx = newNodeIndex(parseByLanguage(lang, cf.Path, cf.NewContent))
				}
				if len(cf.OldContent) > 0 {
					oldIdx = newNodeIndex(parseByLanguage(lang, oldPathOf(cf), cf.OldContent))
				}
				if newIdx.hasError {
					fs.ParseError = newIdx.errMsg
				} else if oldIdx.hasError && cf.ChangeType == "deleted" {
					fs.ParseError = oldIdx.errMsg
				}
			}
			fileChunks = buildFileChunks(cf, lang, astSupported, newIdx, oldIdx)
		}

		fs.ChunkCount = len(fileChunks)
		results[i] = fileResult{summary: fs, chunks: fileChunks, lang: lang, isBin: cf.IsBinary, astSupp: astSupported}
	}

	workers := min(runtime.GOMAXPROCS(0), len(res.Files))
	if workers <= 1 || len(res.Files) < 4 {
		for i := range res.Files {
			processFile(i)
		}
	} else {
		jobs := make(chan int, len(res.Files))
		for i := range res.Files {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					processFile(i)
				}
			}()
		}
		wg.Wait()
	}

	langSet := map[string]struct{}{}
	totalChunks := 0
	for i := range results {
		totalChunks += len(results[i].chunks)
	}
	builtChunks := make([]manifest.Chunk, 0, totalChunks)

	for i, r := range results {
		m.Files[i] = r.summary
		builtChunks = append(builtChunks, r.chunks...)
		if r.lang != "" && !r.isBin {
			langSet[r.lang] = struct{}{}
		}
		if r.isBin {
			m.Stats.BinaryFiles++
		} else if !r.astSupp {
			m.Stats.UnsupportedFiles++
		}
	}

	// Deterministic sort: path, then first available line, then kind, then symbol.
	slices.SortStableFunc(builtChunks, func(a, b manifest.Chunk) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(chunkStartLine(a), chunkStartLine(b)),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Symbol, b.Symbol),
		)
	})

	for i := range builtChunks {
		builtChunks[i].ID = fmt.Sprintf("c_%04d", i+1)
		switch builtChunks[i].MappingStatus {
		case manifest.MappingExact:
			m.Stats.ExactChunks++
		case manifest.MappingFallback:
			m.Stats.FallbackChunks++
		default:
			m.Stats.UnavailableChunks++
		}
	}

	m.Chunks = builtChunks
	m.Stats.FilesTotal = len(m.Files)
	m.Stats.ChunksTotal = len(m.Chunks)
	langs := slices.Sorted(maps.Keys(langSet))
	if langs == nil {
		langs = []string{}
	}
	m.Repository.Languages = langs
	return m
}

func oldPathOf(cf git.ChangedFile) string {
	if cf.OldPath != "" {
		return cf.OldPath
	}
	return cf.Path
}

func parseByLanguage(lang, filename string, src []byte) parser.ParseResult {
	switch lang {
	case "go":
		return goparser.Parse(filename, src)
	case "typescript":
		return tsparser.Parse(src, false)
	case "tsx":
		return tsparser.Parse(src, true)
	default:
		return parser.ParseResult{}
	}
}

func buildFileChunks(cf git.ChangedFile, lang string, astSupported bool, newIdx, oldIdx nodeIndex) []manifest.Chunk {
	var raw []manifest.Chunk
	merged := map[mergeKey]int{}
	oldPath := oldPathOf(cf)

	addOrMerge := func(c manifest.Chunk, merge bool, astStart int) {
		if merge {
			k := mergeKey{path: c.Path, kind: c.Kind, symbol: c.Symbol, startLine: astStart}
			if c.Kind == string(parser.KindImport) {
				k.startLine = 0
			}
			if idx, ok := merged[k]; ok {
				existing := &raw[idx]
				existing.DiffHunks = append(existing.DiffHunks, c.DiffHunks...)
				existing.HunkLocations = append(existing.HunkLocations, c.HunkLocations...)
				existing.Location = widenChunkLocation(existing.Location, c.Location)
				if existing.ASTLocation != nil && c.ASTLocation != nil {
					w := widenChunkLocation(*existing.ASTLocation, *c.ASTLocation)
					existing.ASTLocation = &w
				}
				return
			}
			merged[k] = len(raw)
		}
		raw = append(raw, c)
	}

	addFallback := func(changeType string, status manifest.MappingStatus, reason string, hLoc manifest.ChunkLocation, mHunk manifest.DiffHunk) {
		addOrMerge(manifest.Chunk{
			Path: cf.Path, OldPath: cf.OldPath, Language: lang,
			Kind: string(parser.KindHunk), ChangeType: changeType,
			MappingStatus: status, MappingReason: reason,
			Location: hLoc, HunkLocations: []manifest.ChunkLocation{hLoc}, DiffHunks: []manifest.DiffHunk{mHunk},
		}, false, 0)
	}

	for _, h := range cf.Hunks {
		mHunk := toManifestHunk(h)
		hLoc := hunkChunkLocation(cf, h)

		if !astSupported {
			status := manifest.MappingFallback
			if cf.ChangeType == "deleted" {
				status = manifest.MappingUnavailable
			}
			addFallback(cf.ChangeType, status, "no AST parser for language; hunk-level fallback", hLoc, mHunk)
			continue
		}

		// Pure addition hunk covering multiple top-level AST nodes (e.g. new/untracked file).
		if isPureType(h, diff.LineAdded) && len(newIdx.nodes) > 0 && !newIdx.hasError {
			if split := splitPureHunkByAST(cf, lang, h, newIdx.nodes, true); len(split) > 0 {
				for _, sc := range split {
					addOrMerge(sc, sc.MappingStatus == manifest.MappingExact, chunkStartLine(sc))
				}
				continue
			}
		}

		// Pure deletion hunk for a deleted file.
		if cf.ChangeType == "deleted" && isPureType(h, diff.LineRemoved) && len(oldIdx.nodes) > 0 && !oldIdx.hasError {
			if split := splitPureHunkByAST(cf, lang, h, oldIdx.nodes, false); len(split) > 0 {
				for _, sc := range split {
					addOrMerge(sc, false, 0)
				}
				continue
			}
		}

		newStart, newEnd, hasNew := changedLineRange(h, true)
		oldStart, oldEnd, hasOld := changedLineRange(h, false)

		// Deleted file: match old AST if clean, always preserve old location and keep New=nil.
		if cf.ChangeType == "deleted" {
			if hasOld && len(oldIdx.nodes) > 0 && !oldIdx.overlapsError(oldStart, oldEnd) && !(lang == "go" && oldIdx.hasError) {
				if node := oldIdx.matchNode(oldStart, oldEnd); node != nil {
					loc := manifest.ChunkLocation{Old: &manifest.SourceLocation{Path: oldPath, StartLine: node.StartLine, EndLine: node.EndLine}}
					astLoc := loc
					addOrMerge(manifest.Chunk{
						Path: cf.Path, OldPath: cf.OldPath, Language: lang,
						Kind: string(node.Kind), Symbol: node.Symbol, ChangeType: "deleted",
						MappingStatus: manifest.MappingUnavailable,
						MappingReason: "deleted file has no current source location; showing old AST location",
						Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{hLoc}, DiffHunks: []manifest.DiffHunk{mHunk},
					}, true, node.StartLine)
					continue
				}
			}
			addFallback("deleted", manifest.MappingUnavailable, "deleted file has no current source location", hLoc, mHunk)
			continue
		}

		// Standard hunk with added/modified lines on the new side.
		if hasNew {
			if (lang == "go" && newIdx.hasError) || newIdx.overlapsError(newStart, newEnd) {
				addFallback(cf.ChangeType, manifest.MappingFallback, "AST parse error overlaps changed lines; hunk-level fallback", hLoc, mHunk)
				continue
			}

			touched := touchedNodes(newIdx, h, diff.LineAdded)
			deletedNodes := deletedOldNodesInHunk(oldIdx, newIdx, h)
			if len(touched) > 1 || (len(touched) >= 1 && len(deletedNodes) > 0) {
				if splitChunks := splitMixedHunkByAST(cf, lang, h, touched, deletedNodes, oldIdx); len(splitChunks) > 0 {
					for _, sc := range splitChunks {
						addOrMerge(sc, sc.MappingStatus == manifest.MappingExact, chunkStartLine(sc))
					}
					continue
				}
			}

			if node := newIdx.matchNode(newStart, newEnd); node != nil {
				loc := manifest.ChunkLocation{New: &manifest.SourceLocation{Path: cf.Path, StartLine: node.StartLine, EndLine: node.EndLine}}
				if hasOld && len(oldIdx.nodes) > 0 && !oldIdx.hasError {
					if oldNode := oldIdx.findSameSymbol(node.Kind, node.Symbol); oldNode != nil {
						loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}
					} else {
						loc.Old = hLoc.Old
					}
				}
				astLoc := loc
				addOrMerge(manifest.Chunk{
					Path: cf.Path, OldPath: cf.OldPath, Language: lang,
					Kind: string(node.Kind), Symbol: node.Symbol, ChangeType: cf.ChangeType,
					MappingStatus: manifest.MappingExact,
					Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{hLoc}, DiffHunks: []manifest.DiffHunk{mHunk},
				}, true, node.StartLine)
				continue
			}
		}

		// Pure deletion hunk (possibly with context lines) inside a still-existing file.
		if !hasNew && hasOld {
			if (lang == "go" && oldIdx.hasError) || oldIdx.overlapsError(oldStart, oldEnd) {
				addFallback("deleted", manifest.MappingFallback, "old AST parse error; hunk-level fallback", hLoc, mHunk)
				continue
			}
			touchedOld := touchedNodes(oldIdx, h, diff.LineRemoved)
			if len(touchedOld) > 1 {
				if split := splitDeletionHunkByAST(cf, lang, h, touchedOld, newIdx, oldIdx); len(split) > 0 {
					for _, sc := range split {
						addOrMerge(sc, sc.MappingStatus == manifest.MappingExact, chunkStartLine(sc))
					}
					continue
				}
			}
			if oldNode := oldIdx.matchNode(oldStart, oldEnd); oldNode != nil {
				loc := manifest.ChunkLocation{Old: &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}}
				status := manifest.MappingUnavailable
				reason := "removed AST node has no current source location"
				changeType := "deleted"
				if newNode := newIdx.findSameSymbol(oldNode.Kind, oldNode.Symbol); newNode != nil {
					loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: newNode.StartLine, EndLine: newNode.EndLine}
					status = manifest.MappingExact
					reason = ""
					changeType = "modified"
				}
				astLoc := loc
				addOrMerge(manifest.Chunk{
					Path: cf.Path, OldPath: cf.OldPath, Language: lang,
					Kind: string(oldNode.Kind), Symbol: oldNode.Symbol, ChangeType: changeType,
					MappingStatus: status, MappingReason: reason,
					Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{hLoc}, DiffHunks: []manifest.DiffHunk{mHunk},
				}, status == manifest.MappingExact, chunkStartLine(manifest.Chunk{Location: loc}))
				continue
			}
		}

		// Final fallback: keep as hunk chunk so no changed line is ever dropped.
		addFallback(cf.ChangeType, manifest.MappingFallback, "no matching AST node; hunk-level fallback", hLoc, mHunk)
	}

	return raw
}

func isPureType(h diff.Hunk, want diff.LineType) bool {
	if len(h.Lines) == 0 {
		return false
	}
	for _, l := range h.Lines {
		if l.Type != want {
			return false
		}
	}
	return true
}

// selectTopLevelNodes returns non-enclosed AST nodes sorted by (StartLine, -EndLine).
// Unlike filtering by Parent != "", this keeps Go methods (whose struct doesn't enclose them)
// while collapsing TS/TSX class methods inside their enclosing class span.
func selectTopLevelNodes(nodes []parser.ASTNode) []parser.ASTNode {
	top := make([]parser.ASTNode, 0, len(nodes))
	maxEnd := 0
	for _, n := range nodes {
		if n.Parent != "" && n.EndLine <= maxEnd {
			// Enclosed inside an already-kept outer node (e.g. TS class method).
			continue
		}
		top = append(top, n)
		if n.EndLine > maxEnd {
			maxEnd = n.EndLine
		}
	}
	return top
}

// splitPureHunkByAST splits a pure-add or pure-delete hunk into top-level AST node chunks in O(L + N).
func splitPureHunkByAST(cf git.ChangedFile, lang string, h diff.Hunk, sortedNodes []parser.ASTNode, isAdd bool) []manifest.Chunk {
	if len(sortedNodes) == 0 || len(h.Lines) == 0 {
		return nil
	}
	top := selectTopLevelNodes(sortedNodes)
	if len(top) <= 1 {
		return nil
	}

	lineNum := func(l diff.Line) int {
		if isAdd {
			return l.NewLine
		}
		return l.OldLine
	}

	oldPath := oldPathOf(cf)
	buckets := make([][]manifest.DiffLine, len(top))
	var leftover []manifest.DiffLine
	nodeIdx := 0

	for _, l := range h.Lines {
		ln := lineNum(l)
		for nodeIdx < len(top) && top[nodeIdx].EndLine < ln {
			nodeIdx++
		}
		if nodeIdx < len(top) && ln >= top[nodeIdx].StartLine && ln <= top[nodeIdx].EndLine {
			buckets[nodeIdx] = append(buckets[nodeIdx], toManifestLine(l))
		} else if l.Code != "" {
			leftover = append(leftover, toManifestLine(l))
		}
	}

	var out []manifest.Chunk
	for i, lines := range buckets {
		if len(lines) == 0 {
			continue
		}
		n := top[i]
		var loc manifest.ChunkLocation
		var status manifest.MappingStatus
		var reason, changeType string
		if isAdd {
			loc = manifest.ChunkLocation{New: &manifest.SourceLocation{Path: cf.Path, StartLine: n.StartLine, EndLine: n.EndLine}}
			status, changeType = manifest.MappingExact, "added"
		} else {
			loc = manifest.ChunkLocation{Old: &manifest.SourceLocation{Path: oldPath, StartLine: n.StartLine, EndLine: n.EndLine}}
			status, changeType = manifest.MappingUnavailable, "deleted"
			reason = "deleted file has no current source location; showing old AST location"
		}
		astLoc := loc
		out = append(out, manifest.Chunk{
			Path: cf.Path, OldPath: cf.OldPath, Language: lang,
			Kind: string(n.Kind), Symbol: n.Symbol, ChangeType: changeType,
			MappingStatus: status, MappingReason: reason,
			Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{loc},
			DiffHunks: []manifest.DiffHunk{buildSubHunk(lines, isAdd)},
		})
	}

	if len(leftover) > 0 {
		dh := buildSubHunk(leftover, isAdd)
		var loc manifest.ChunkLocation
		var status manifest.MappingStatus
		var changeType string
		if isAdd {
			loc = manifest.ChunkLocation{New: &manifest.SourceLocation{Path: cf.Path, StartLine: dh.NewStart, EndLine: dh.NewStart + dh.NewCount - 1}}
			status, changeType = manifest.MappingFallback, "added"
		} else {
			loc = manifest.ChunkLocation{Old: &manifest.SourceLocation{Path: oldPath, StartLine: dh.OldStart, EndLine: dh.OldStart + dh.OldCount - 1}}
			status, changeType = manifest.MappingUnavailable, "deleted"
		}
		out = append(out, manifest.Chunk{
			Path: cf.Path, OldPath: cf.OldPath, Language: lang,
			Kind: string(parser.KindModule), ChangeType: changeType,
			MappingStatus: status, MappingReason: "lines outside top-level AST nodes",
			Location: loc, HunkLocations: []manifest.ChunkLocation{loc},
			DiffHunks: []manifest.DiffHunk{dh},
		})
	}
	return out
}

// splitDeletionHunkByAST splits a multi-node removal hunk (with context lines) across old AST nodes.
func splitDeletionHunkByAST(cf git.ChangedFile, lang string, h diff.Hunk, oldNodes []parser.ASTNode, newIdx, oldIdx nodeIndex) []manifest.Chunk {
	if len(oldNodes) <= 1 || len(h.Lines) == 0 {
		return nil
	}
	owner := make([]int, len(h.Lines))
	for i := range owner {
		owner[i] = -1
	}
	for i, l := range h.Lines {
		if l.OldLine <= 0 {
			continue
		}
		if n := oldIdx.matchNode(l.OldLine, l.OldLine); n != nil {
			for slot, on := range oldNodes {
				if on.Kind == n.Kind && on.Symbol == n.Symbol && on.StartLine == n.StartLine {
					owner[i] = slot
					break
				}
			}
		}
	}
	propagateOwners(owner, h.Lines)

	oldPath := oldPathOf(cf)
	buckets := make([][]manifest.DiffLine, len(oldNodes))
	hasChange := make([]bool, len(oldNodes))
	var leftover []manifest.DiffLine
	for i, l := range h.Lines {
		slot := owner[i]
		if slot >= 0 {
			buckets[slot] = append(buckets[slot], toManifestLine(l))
			if l.Type != diff.LineContext {
				hasChange[slot] = true
			}
		} else if l.Type != diff.LineContext && !stringsTrimEmpty(l.Code) {
			leftover = append(leftover, toManifestLine(l))
		}
	}

	var out []manifest.Chunk
	for slot, lines := range buckets {
		if !hasChange[slot] || len(lines) == 0 {
			continue
		}
		oldNode := oldNodes[slot]
		loc := manifest.ChunkLocation{Old: &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}}
		status, changeType, reason := manifest.MappingUnavailable, "deleted", "removed AST node has no current source location"
		if newNode := newIdx.findSameSymbol(oldNode.Kind, oldNode.Symbol); newNode != nil {
			loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: newNode.StartLine, EndLine: newNode.EndLine}
			status, changeType, reason = manifest.MappingExact, "modified", ""
		}
		astLoc := loc
		out = append(out, manifest.Chunk{
			Path: cf.Path, OldPath: cf.OldPath, Language: lang,
			Kind: string(oldNode.Kind), Symbol: oldNode.Symbol, ChangeType: changeType,
			MappingStatus: status, MappingReason: reason,
			Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{loc},
			DiffHunks: []manifest.DiffHunk{buildMixedSubHunk(lines)},
		})
	}
	if len(leftover) > 0 {
		out = append(out, leftoverFallbackChunk(cf, lang, oldPath, leftover))
	}
	return out
}

func buildSubHunk(lines []manifest.DiffLine, isAdd bool) manifest.DiffHunk {
	if len(lines) == 0 {
		return manifest.DiffHunk{}
	}
	if isAdd {
		start, end := lines[0].NewLine, lines[len(lines)-1].NewLine
		count := max(end-start+1, len(lines))
		return manifest.DiffHunk{Header: fmt.Sprintf("@@ -0,0 +%d,%d @@", start, count), NewStart: start, NewCount: count, Lines: lines}
	}
	start, end := lines[0].OldLine, lines[len(lines)-1].OldLine
	count := max(end-start+1, len(lines))
	return manifest.DiffHunk{Header: fmt.Sprintf("@@ -%d,%d +0,0 @@", start, count), OldStart: start, OldCount: count, Lines: lines}
}

func changedLineRange(h diff.Hunk, newSide bool) (start, end int, ok bool) {
	want := diff.LineRemoved
	if newSide {
		want = diff.LineAdded
	}
	for _, l := range h.Lines {
		if l.Type != want {
			continue
		}
		ln := l.OldLine
		if newSide {
			ln = l.NewLine
		}
		if ln <= 0 {
			continue
		}
		if !ok || ln < start {
			start = ln
		}
		if !ok || ln > end {
			end = ln
		}
		ok = true
	}
	return start, end, ok
}

func touchedNodes(idx nodeIndex, h diff.Hunk, want diff.LineType) []parser.ASTNode {
	if len(idx.nodes) == 0 {
		return nil
	}
	type nodeKey struct {
		kind  parser.NodeKind
		sym   string
		start int
	}
	seen := map[nodeKey]parser.ASTNode{}
	for _, l := range h.Lines {
		if l.Type != want {
			continue
		}
		ln := l.OldLine
		if want == diff.LineAdded {
			ln = l.NewLine
		}
		if ln <= 0 {
			continue
		}
		n := idx.matchNode(ln, ln)
		if n == nil {
			continue
		}
		seen[nodeKey{n.Kind, n.Symbol, n.StartLine}] = *n
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]parser.ASTNode, 0, len(seen))
	for _, n := range seen {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b parser.ASTNode) int {
		return cmp.Or(cmp.Compare(a.StartLine, b.StartLine), cmp.Compare(b.EndLine, a.EndLine))
	})
	return out
}

func deletedOldNodesInHunk(oldIdx, newIdx nodeIndex, h diff.Hunk) []parser.ASTNode {
	if oldIdx.hasError || len(oldIdx.nodes) == 0 {
		return nil
	}
	type nodeKey struct {
		kind  parser.NodeKind
		sym   string
		start int
	}
	seen := map[nodeKey]parser.ASTNode{}
	for _, l := range h.Lines {
		if l.Type != diff.LineRemoved || l.OldLine <= 0 {
			continue
		}
		oldNode := oldIdx.matchNode(l.OldLine, l.OldLine)
		if oldNode == nil || newIdx.findSameSymbol(oldNode.Kind, oldNode.Symbol) != nil {
			continue
		}
		seen[nodeKey{oldNode.Kind, oldNode.Symbol, oldNode.StartLine}] = *oldNode
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]parser.ASTNode, 0, len(seen))
	for _, n := range seen {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b parser.ASTNode) int {
		return cmp.Or(cmp.Compare(a.StartLine, b.StartLine), cmp.Compare(b.EndLine, a.EndLine))
	})
	return out
}

// propagateOwners assigns unowned removed and blank-changed lines to their nearest neighbor in O(L).
func propagateOwners(owner []int, lines []diff.Line) {
	n := len(lines)
	nextOwner := make([]int, n)
	cur := -1
	for i := n - 1; i >= 0; i-- {
		if owner[i] != -1 {
			cur = owner[i]
		} else if lines[i].Type == diff.LineContext && stringsTrimEmpty(lines[i].Code) {
			cur = -1
		}
		nextOwner[i] = cur
	}
	prevOwner := -1
	for i := range n {
		if owner[i] != -1 {
			prevOwner = owner[i]
			continue
		}
		if lines[i].Type == diff.LineRemoved {
			if nextOwner[i] != -1 {
				owner[i] = nextOwner[i]
			} else if prevOwner != -1 {
				owner[i] = prevOwner
			}
		} else if lines[i].Type != diff.LineContext && stringsTrimEmpty(lines[i].Code) {
			if prevOwner != -1 {
				owner[i] = prevOwner
			} else if nextOwner[i] != -1 {
				owner[i] = nextOwner[i]
			}
		}
	}
}

// splitMixedHunkByAST splits a multi-node unified diff hunk in O(L + N + S).
func splitMixedHunkByAST(cf git.ChangedFile, lang string, h diff.Hunk, newNodes, deletedNodes []parser.ASTNode, oldIdx nodeIndex) []manifest.Chunk {
	totalSlots := len(newNodes) + len(deletedNodes)
	if totalSlots == 0 || (len(newNodes) <= 1 && len(deletedNodes) == 0) || len(h.Lines) == 0 {
		return nil
	}

	owner := make([]int, len(h.Lines))
	for i := range owner {
		owner[i] = -1
	}

	type nodeKey struct {
		kind  parser.NodeKind
		sym   string
		start int
	}
	deletedSlot := make(map[nodeKey]int, len(deletedNodes))
	for idx, n := range deletedNodes {
		deletedSlot[nodeKey{n.Kind, n.Symbol, n.StartLine}] = len(newNodes) + idx
	}
	newSymSlot := make(map[symbolKey]int, len(newNodes))
	for idx, n := range newNodes {
		if n.Symbol != "" {
			newSymSlot[symbolKey{n.Kind, n.Symbol}] = idx
		}
	}

	// Pass 1: assign lines with NewLine to newNodes using a linear cursor.
	cursor := 0
	for i, l := range h.Lines {
		if l.NewLine <= 0 {
			continue
		}
		for cursor < len(newNodes) && newNodes[cursor].EndLine < l.NewLine {
			cursor++
		}
		if cursor < len(newNodes) && l.NewLine >= newNodes[cursor].StartLine && l.NewLine <= newNodes[cursor].EndLine {
			owner[i] = cursor
			continue
		}
		// Fallback for nested/overlapping node ranges.
		for idx, n := range newNodes {
			if l.NewLine >= n.StartLine && l.NewLine <= n.EndLine {
				owner[i] = idx
				break
			}
		}
	}

	// Pass 2: assign removed lines to deletedNodes (or matching symbol in newNodes).
	if !oldIdx.hasError && len(oldIdx.nodes) > 0 {
		for i, l := range h.Lines {
			if l.Type != diff.LineRemoved || owner[i] != -1 || l.OldLine <= 0 {
				continue
			}
			oldNode := oldIdx.matchNode(l.OldLine, l.OldLine)
			if oldNode == nil {
				continue
			}
			if slot, ok := deletedSlot[nodeKey{oldNode.Kind, oldNode.Symbol, oldNode.StartLine}]; ok {
				owner[i] = slot
			} else if slot, ok := newSymSlot[symbolKey{oldNode.Kind, oldNode.Symbol}]; ok {
				owner[i] = slot
			}
		}
	}

	// Pass 3 & 4: O(L) owner propagation for unassigned removed and blank changed lines.
	propagateOwners(owner, h.Lines)

	// Single-pass bucketing.
	buckets := make([][]manifest.DiffLine, totalSlots)
	hasChange := make([]bool, totalSlots)
	var leftover []manifest.DiffLine
	for i, l := range h.Lines {
		slot := owner[i]
		if slot >= 0 {
			buckets[slot] = append(buckets[slot], toManifestLine(l))
			if l.Type != diff.LineContext {
				hasChange[slot] = true
			}
		} else if l.Type != diff.LineContext {
			leftover = append(leftover, toManifestLine(l))
		}
	}

	oldPath := oldPathOf(cf)
	out := make([]manifest.Chunk, 0, totalSlots)
	for slot, lines := range buckets {
		if !hasChange[slot] || len(lines) == 0 {
			continue
		}
		dh := buildMixedSubHunk(lines)
		if slot < len(newNodes) {
			n := newNodes[slot]
			loc := manifest.ChunkLocation{New: &manifest.SourceLocation{Path: cf.Path, StartLine: n.StartLine, EndLine: n.EndLine}}
			if len(oldIdx.nodes) > 0 && !oldIdx.hasError {
				if oldNode := oldIdx.findSameSymbol(n.Kind, n.Symbol); oldNode != nil {
					loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}
				}
			}
			astLoc := loc
			out = append(out, manifest.Chunk{
				Path: cf.Path, OldPath: cf.OldPath, Language: lang,
				Kind: string(n.Kind), Symbol: n.Symbol, ChangeType: cf.ChangeType,
				MappingStatus: manifest.MappingExact,
				Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{loc}, DiffHunks: []manifest.DiffHunk{dh},
			})
		} else {
			oldNode := deletedNodes[slot-len(newNodes)]
			loc := manifest.ChunkLocation{Old: &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}}
			astLoc := loc
			out = append(out, manifest.Chunk{
				Path: cf.Path, OldPath: cf.OldPath, Language: lang,
				Kind: string(oldNode.Kind), Symbol: oldNode.Symbol, ChangeType: "deleted",
				MappingStatus: manifest.MappingUnavailable, MappingReason: "removed AST node has no current source location",
				Location: loc, ASTLocation: &astLoc, HunkLocations: []manifest.ChunkLocation{loc}, DiffHunks: []manifest.DiffHunk{dh},
			})
		}
	}

	if len(leftover) > 0 {
		out = append(out, leftoverFallbackChunk(cf, lang, oldPath, leftover))
	}
	return out
}

func leftoverFallbackChunk(cf git.ChangedFile, lang, oldPath string, leftover []manifest.DiffLine) manifest.Chunk {
	dh := buildMixedSubHunk(leftover)
	var loc manifest.ChunkLocation
	if dh.OldStart > 0 && dh.OldCount > 0 {
		loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: dh.OldStart, EndLine: dh.OldStart + dh.OldCount - 1}
	}
	if dh.NewStart > 0 && dh.NewCount > 0 {
		loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: dh.NewStart, EndLine: dh.NewStart + dh.NewCount - 1}
	}
	return manifest.Chunk{
		Path: cf.Path, OldPath: cf.OldPath, Language: lang,
		Kind: string(parser.KindHunk), ChangeType: cf.ChangeType,
		MappingStatus: manifest.MappingFallback, MappingReason: "changed lines outside matched AST nodes",
		Location: loc, HunkLocations: []manifest.ChunkLocation{loc}, DiffHunks: []manifest.DiffHunk{dh},
	}
}

func buildMixedSubHunk(lines []manifest.DiffLine) manifest.DiffHunk {
	var oldMin, oldMax, newMin, newMax int
	for _, l := range lines {
		if l.OldLine > 0 {
			if oldMin == 0 || l.OldLine < oldMin {
				oldMin = l.OldLine
			}
			if l.OldLine > oldMax {
				oldMax = l.OldLine
			}
		}
		if l.NewLine > 0 {
			if newMin == 0 || l.NewLine < newMin {
				newMin = l.NewLine
			}
			if l.NewLine > newMax {
				newMax = l.NewLine
			}
		}
	}
	oldCount, newCount := 0, 0
	if oldMin > 0 {
		oldCount = oldMax - oldMin + 1
	}
	if newMin > 0 {
		newCount = newMax - newMin + 1
	}
	return manifest.DiffHunk{
		Header: fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldMin, oldCount, newMin, newCount),
		OldStart: oldMin, OldCount: oldCount, NewStart: newMin, NewCount: newCount, Lines: lines,
	}
}

func stringsTrimEmpty(s string) bool {
	for i := range len(s) {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\r' {
			return false
		}
	}
	return true
}

func hunkChunkLocation(cf git.ChangedFile, h diff.Hunk) manifest.ChunkLocation {
	var loc manifest.ChunkLocation
	if h.OldStart > 0 && h.OldCount > 0 {
		loc.Old = &manifest.SourceLocation{Path: oldPathOf(cf), StartLine: h.OldStart, EndLine: h.OldStart + h.OldCount - 1}
	}
	if cf.ChangeType != "deleted" && h.NewStart > 0 && h.NewCount > 0 {
		loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: h.NewStart, EndLine: h.NewStart + h.NewCount - 1}
	}
	return loc
}

func fileFallbackLocation(cf git.ChangedFile) manifest.ChunkLocation {
	var loc manifest.ChunkLocation
	if cf.ChangeType != "added" && (cf.OldPath != "" || cf.Path != "") {
		loc.Old = &manifest.SourceLocation{Path: oldPathOf(cf), StartLine: 1, EndLine: 1}
	}
	if cf.ChangeType != "deleted" {
		loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: 1, EndLine: 1}
	}
	return loc
}

func widenChunkLocation(a, b manifest.ChunkLocation) manifest.ChunkLocation {
	out := a
	if b.Old != nil {
		if out.Old == nil {
			cp := *b.Old
			out.Old = &cp
		} else {
			out.Old.StartLine = min(out.Old.StartLine, b.Old.StartLine)
			out.Old.EndLine = max(out.Old.EndLine, b.Old.EndLine)
		}
	}
	if b.New != nil {
		if out.New == nil {
			cp := *b.New
			out.New = &cp
		} else {
			out.New.StartLine = min(out.New.StartLine, b.New.StartLine)
			out.New.EndLine = max(out.New.EndLine, b.New.EndLine)
		}
	}
	return out
}

func toManifestHunk(h diff.Hunk) manifest.DiffHunk {
	lines := make([]manifest.DiffLine, len(h.Lines))
	for i, l := range h.Lines {
		lines[i] = toManifestLine(l)
	}
	return manifest.DiffHunk{
		Header: h.Header, OldStart: h.OldStart, OldCount: h.OldCount,
		NewStart: h.NewStart, NewCount: h.NewCount, Lines: lines,
	}
}

func toManifestLine(l diff.Line) manifest.DiffLine {
	return manifest.DiffLine{Type: string(l.Type), OldLine: l.OldLine, NewLine: l.NewLine, Code: l.Code}
}

func chunkStartLine(c manifest.Chunk) int {
	if c.Location.New != nil {
		return c.Location.New.StartLine
	}
	if c.Location.Old != nil {
		return c.Location.Old.StartLine
	}
	return 0
}
