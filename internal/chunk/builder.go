package chunk

import (
	"fmt"
	"sort"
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
		Files:  make([]manifest.FileSummary, 0, len(res.Files)),
		Chunks: make([]manifest.Chunk, 0),
	}

	langSet := map[string]struct{}{}
	var builtChunks []manifest.Chunk

	for _, cf := range res.Files {
		lang := parser.DetectLanguage(cf.Path)
		astSupported := parser.IsASTSupported(lang)
		if lang != "" && !cf.IsBinary {
			langSet[lang] = struct{}{}
		}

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
		if cf.IsBinary || cf.Oversized {
			reason := "binary file cannot be semantically parsed"
			if cf.Oversized {
				reason = "file exceeds max text analysis size limit"
			}
			fileChunks = append(fileChunks, manifest.Chunk{
				Path:          cf.Path,
				OldPath:       cf.OldPath,
				Language:      lang,
				Kind:          string(parser.KindFile),
				ChangeType:    cf.ChangeType,
				MappingStatus: manifest.MappingUnavailable,
				MappingReason: reason,
				IsBinary:      cf.IsBinary,
				Truncated:     cf.Oversized,
				Location:      fileFallbackLocation(cf),
				DiffHunks:     []manifest.DiffHunk{},
			})
		} else if len(cf.Hunks) == 0 {
			// Pure rename or empty file change: keep explicitly.
			status := manifest.MappingFallback
			if cf.ChangeType == "deleted" {
				status = manifest.MappingUnavailable
			}
			fileChunks = append(fileChunks, manifest.Chunk{
				Path:          cf.Path,
				OldPath:       cf.OldPath,
				Language:      lang,
				Kind:          string(parser.KindFile),
				ChangeType:    cf.ChangeType,
				MappingStatus: status,
				MappingReason: "no diff hunks (e.g. rename-only or empty file)",
				Location:      fileFallbackLocation(cf),
				DiffHunks:     []manifest.DiffHunk{},
			})
		} else {
			var newAST, oldAST parser.ParseResult
			if astSupported {
				if len(cf.NewContent) > 0 {
					newAST = parseByLanguage(lang, cf.Path, cf.NewContent)
				}
				if len(cf.OldContent) > 0 {
					oldPath := cf.OldPath
					if oldPath == "" {
						oldPath = cf.Path
					}
					oldAST = parseByLanguage(lang, oldPath, cf.OldContent)
				}
				if newAST.HasError {
					fs.ParseError = newAST.ErrorMsg
				} else if oldAST.HasError && cf.ChangeType == "deleted" {
					fs.ParseError = oldAST.ErrorMsg
				}
			}
			fileChunks = buildFileChunks(cf, lang, astSupported, newAST, oldAST)
		}

		fs.ChunkCount = len(fileChunks)
		m.Files = append(m.Files, fs)
		builtChunks = append(builtChunks, fileChunks...)

		if cf.IsBinary {
			m.Stats.BinaryFiles++
		} else if !astSupported {
			m.Stats.UnsupportedFiles++
		}
	}

	// Deterministic sort: path, then first available line, then kind, then symbol.
	sort.SliceStable(builtChunks, func(i, j int) bool {
		a, b := builtChunks[i], builtChunks[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		la, lb := chunkSortLine(a), chunkSortLine(b)
		if la != lb {
			return la < lb
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Symbol < b.Symbol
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

	langs := make([]string, 0, len(langSet))
	for l := range langSet {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	m.Repository.Languages = langs

	return m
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

func buildFileChunks(cf git.ChangedFile, lang string, astSupported bool, newAST, oldAST parser.ParseResult) []manifest.Chunk {
	var raw []manifest.Chunk
	merged := map[mergeKey]int{}

	addOrMerge := func(c manifest.Chunk, merge bool, astStart int) {
		if merge {
			k := mergeKey{
				path:      c.Path,
				kind:      c.Kind,
				symbol:    c.Symbol,
				startLine: astStart,
			}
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

	for _, h := range cf.Hunks {
		mHunk := toManifestHunk(h)
		hLoc := hunkChunkLocation(cf, h)

		if !astSupported {
			status := manifest.MappingFallback
			if cf.ChangeType == "deleted" {
				status = manifest.MappingUnavailable
			}
			addOrMerge(manifest.Chunk{
				Path:          cf.Path,
				OldPath:       cf.OldPath,
				Language:      lang,
				Kind:          string(parser.KindHunk),
				ChangeType:    cf.ChangeType,
				MappingStatus: status,
				MappingReason: "no AST parser for language; hunk-level fallback",
				Location:      hLoc,
				HunkLocations: []manifest.ChunkLocation{hLoc},
				DiffHunks:     []manifest.DiffHunk{mHunk},
			}, false, 0)
			continue
		}

		// Pure addition hunk covering multiple top-level AST nodes (e.g. new/untracked file).
		if isPureAddition(h) && len(newAST.Nodes) > 0 && !newAST.HasError {
			split := splitPureHunkByAST(cf, lang, h, newAST.Nodes, true)
			if len(split) > 0 {
				for _, sc := range split {
					addOrMerge(sc, sc.MappingStatus == manifest.MappingExact, chunkStartLine(sc))
				}
				continue
			}
		}

		// Pure deletion hunk covering multiple top-level AST nodes (e.g. deleted file).
		if isPureDeletion(h) && len(oldAST.Nodes) > 0 && !oldAST.HasError {
			split := splitPureHunkByAST(cf, lang, h, oldAST.Nodes, false)
			if len(split) > 0 {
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
			if hasOld && len(oldAST.Nodes) > 0 && !oldAST.OverlapsError(oldStart, oldEnd) && !(lang == "go" && oldAST.HasError) {
				if node := matchNode(oldAST.Nodes, oldStart, oldEnd); node != nil {
					oldPath := cf.OldPath
					if oldPath == "" {
						oldPath = cf.Path
					}
					loc := manifest.ChunkLocation{
						Old: &manifest.SourceLocation{Path: oldPath, StartLine: node.StartLine, EndLine: node.EndLine},
					}
					astLoc := loc
					addOrMerge(manifest.Chunk{
						Path:          cf.Path,
						OldPath:       cf.OldPath,
						Language:      lang,
						Kind:          string(node.Kind),
						Symbol:        node.Symbol,
						ChangeType:    "deleted",
						MappingStatus: manifest.MappingUnavailable,
						MappingReason: "deleted file has no current source location; showing old AST location",
						Location:      loc,
						ASTLocation:   &astLoc,
						HunkLocations: []manifest.ChunkLocation{hLoc},
						DiffHunks:     []manifest.DiffHunk{mHunk},
					}, true, node.StartLine)
					continue
				}
			}
			addOrMerge(manifest.Chunk{
				Path:          cf.Path,
				OldPath:       cf.OldPath,
				Language:      lang,
				Kind:          string(parser.KindHunk),
				ChangeType:    "deleted",
				MappingStatus: manifest.MappingUnavailable,
				MappingReason: "deleted file has no current source location",
				Location:      hLoc,
				HunkLocations: []manifest.ChunkLocation{hLoc},
				DiffHunks:     []manifest.DiffHunk{mHunk},
			}, false, 0)
			continue
		}

		// Standard hunk with added/modified lines on the new side.
		if hasNew {
			if (lang == "go" && newAST.HasError) || newAST.OverlapsError(newStart, newEnd) {
				addOrMerge(manifest.Chunk{
					Path:          cf.Path,
					OldPath:       cf.OldPath,
					Language:      lang,
					Kind:          string(parser.KindHunk),
					ChangeType:    cf.ChangeType,
					MappingStatus: manifest.MappingFallback,
					MappingReason: "AST parse error overlaps changed lines; hunk-level fallback",
					Location:      hLoc,
					HunkLocations: []manifest.ChunkLocation{hLoc},
					DiffHunks:     []manifest.DiffHunk{mHunk},
				}, false, 0)
				continue
			}

			touched := touchedNodes(newAST.Nodes, h)
			deletedNodes := deletedOldNodesInHunk(oldAST, newAST, h)
			if len(touched) > 1 || (len(touched) >= 1 && len(deletedNodes) > 0) {
				splitChunks := splitMixedHunkByAST(cf, lang, h, touched, deletedNodes, oldAST)
				if len(splitChunks) > 0 {
					for _, sc := range splitChunks {
						addOrMerge(sc, sc.MappingStatus == manifest.MappingExact, chunkStartLine(sc))
					}
					continue
				}
			}

			if node := matchNode(newAST.Nodes, newStart, newEnd); node != nil {
				loc := manifest.ChunkLocation{
					New: &manifest.SourceLocation{Path: cf.Path, StartLine: node.StartLine, EndLine: node.EndLine},
				}
				if hasOld && len(oldAST.Nodes) > 0 && !oldAST.HasError {
					if oldNode := findSameSymbol(oldAST.Nodes, node.Kind, node.Symbol); oldNode != nil {
						oldPath := cf.OldPath
						if oldPath == "" {
							oldPath = cf.Path
						}
						loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}
					} else {
						loc.Old = hLoc.Old
					}
				}
				astLoc := loc
				addOrMerge(manifest.Chunk{
					Path:          cf.Path,
					OldPath:       cf.OldPath,
					Language:      lang,
					Kind:          string(node.Kind),
					Symbol:        node.Symbol,
					ChangeType:    cf.ChangeType,
					MappingStatus: manifest.MappingExact,
					Location:      loc,
					ASTLocation:   &astLoc,
					HunkLocations: []manifest.ChunkLocation{hLoc},
					DiffHunks:     []manifest.DiffHunk{mHunk},
				}, true, node.StartLine)
				continue
			}
		}

		// Pure deletion hunk inside a still-existing file.
		if !hasNew && hasOld {
			if (lang == "go" && oldAST.HasError) || oldAST.OverlapsError(oldStart, oldEnd) {
				addOrMerge(manifest.Chunk{
					Path:          cf.Path,
					OldPath:       cf.OldPath,
					Language:      lang,
					Kind:          string(parser.KindHunk),
					ChangeType:    "deleted",
					MappingStatus: manifest.MappingFallback,
					MappingReason: "old AST parse error; hunk-level fallback",
					Location:      hLoc,
					HunkLocations: []manifest.ChunkLocation{hLoc},
					DiffHunks:     []manifest.DiffHunk{mHunk},
				}, false, 0)
				continue
			}
			if oldNode := matchNode(oldAST.Nodes, oldStart, oldEnd); oldNode != nil {
				oldPath := cf.OldPath
				if oldPath == "" {
					oldPath = cf.Path
				}
				loc := manifest.ChunkLocation{
					Old: &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine},
				}
				status := manifest.MappingUnavailable
				reason := "removed AST node has no current source location"
				changeType := "deleted"
				if newNode := findSameSymbol(newAST.Nodes, oldNode.Kind, oldNode.Symbol); newNode != nil {
					loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: newNode.StartLine, EndLine: newNode.EndLine}
					status = manifest.MappingExact
					reason = ""
					changeType = "modified"
				}
				astLoc := loc
				addOrMerge(manifest.Chunk{
					Path:          cf.Path,
					OldPath:       cf.OldPath,
					Language:      lang,
					Kind:          string(oldNode.Kind),
					Symbol:        oldNode.Symbol,
					ChangeType:    changeType,
					MappingStatus: status,
					MappingReason: reason,
					Location:      loc,
					ASTLocation:   &astLoc,
					HunkLocations: []manifest.ChunkLocation{hLoc},
					DiffHunks:     []manifest.DiffHunk{mHunk},
				}, status == manifest.MappingExact, func() int {
					if loc.New != nil {
						return loc.New.StartLine
					}
					return oldNode.StartLine
				}())
				continue
			}
		}

		// Final fallback: keep as hunk chunk so no changed line is ever dropped.
		addOrMerge(manifest.Chunk{
			Path:          cf.Path,
			OldPath:       cf.OldPath,
			Language:      lang,
			Kind:          string(parser.KindHunk),
			ChangeType:    cf.ChangeType,
			MappingStatus: manifest.MappingFallback,
			MappingReason: "no matching AST node; hunk-level fallback",
			Location:      hLoc,
			HunkLocations: []manifest.ChunkLocation{hLoc},
			DiffHunks:     []manifest.DiffHunk{mHunk},
		}, false, 0)
	}

	return raw
}

func isPureAddition(h diff.Hunk) bool {
	if len(h.Lines) == 0 {
		return false
	}
	for _, l := range h.Lines {
		if l.Type != diff.LineAdded {
			return false
		}
	}
	return true
}

func isPureDeletion(h diff.Hunk) bool {
	if len(h.Lines) == 0 {
		return false
	}
	for _, l := range h.Lines {
		if l.Type != diff.LineRemoved {
			return false
		}
	}
	return true
}

// splitPureHunkByAST splits a pure-add or pure-delete hunk into top-level AST node chunks,
// keeping any uncovered lines (e.g. standalone comments/blank lines) in a fallback hunk chunk.
func splitPureHunkByAST(cf git.ChangedFile, lang string, h diff.Hunk, nodes []parser.ASTNode, isAdd bool) []manifest.Chunk {
	if len(nodes) == 0 || len(h.Lines) == 0 {
		return nil
	}

	// Collect top-level non-class-member nodes; if a class has methods, keep the class span so
	// added/deleted files don't emit duplicate overlapping lines for class + method.
	top := make([]parser.ASTNode, 0, len(nodes))
	for _, n := range nodes {
		if n.Parent != "" {
			continue
		}
		top = append(top, n)
	}
	if len(top) <= 1 {
		return nil
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].StartLine != top[j].StartLine {
			return top[i].StartLine < top[j].StartLine
		}
		return top[i].EndLine > top[j].EndLine
	})

	lineNum := func(l diff.Line) int {
		if isAdd {
			return l.NewLine
		}
		return l.OldLine
	}

	used := make([]bool, len(h.Lines))
	var out []manifest.Chunk

	for _, n := range top {
		var lines []manifest.DiffLine
		for i, l := range h.Lines {
			if used[i] {
				continue
			}
			ln := lineNum(l)
			if ln >= n.StartLine && ln <= n.EndLine {
				used[i] = true
				lines = append(lines, toManifestLine(l))
			}
		}
		if len(lines) == 0 {
			continue
		}
		var loc manifest.ChunkLocation
		var status manifest.MappingStatus
		var reason string
		var changeType string
		if isAdd {
			loc = manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: cf.Path, StartLine: n.StartLine, EndLine: n.EndLine},
			}
			status = manifest.MappingExact
			changeType = "added"
		} else {
			oldPath := cf.OldPath
			if oldPath == "" {
				oldPath = cf.Path
			}
			loc = manifest.ChunkLocation{
				Old: &manifest.SourceLocation{Path: oldPath, StartLine: n.StartLine, EndLine: n.EndLine},
			}
			status = manifest.MappingUnavailable
			reason = "deleted file has no current source location; showing old AST location"
			changeType = "deleted"
		}
		astLoc := loc
		dh := buildSubHunk(lines, isAdd)
		out = append(out, manifest.Chunk{
			Path:          cf.Path,
			OldPath:       cf.OldPath,
			Language:      lang,
			Kind:          string(n.Kind),
			Symbol:        n.Symbol,
			ChangeType:    changeType,
			MappingStatus: status,
			MappingReason: reason,
			Location:      loc,
			ASTLocation:   &astLoc,
			HunkLocations: []manifest.ChunkLocation{loc},
			DiffHunks:     []manifest.DiffHunk{dh},
		})
	}

	// Preserve any non-empty uncovered lines (comments, trailing directives, etc.).
	var leftover []manifest.DiffLine
	for i, l := range h.Lines {
		if !used[i] && l.Code != "" {
			leftover = append(leftover, toManifestLine(l))
		}
	}
	if len(leftover) > 0 {
		dh := buildSubHunk(leftover, isAdd)
		var loc manifest.ChunkLocation
		var status manifest.MappingStatus
		var changeType string
		if isAdd {
			loc = manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: cf.Path, StartLine: dh.NewStart, EndLine: dh.NewStart + dh.NewCount - 1},
			}
			status = manifest.MappingFallback
			changeType = "added"
		} else {
			oldPath := cf.OldPath
			if oldPath == "" {
				oldPath = cf.Path
			}
			loc = manifest.ChunkLocation{
				Old: &manifest.SourceLocation{Path: oldPath, StartLine: dh.OldStart, EndLine: dh.OldStart + dh.OldCount - 1},
			}
			status = manifest.MappingUnavailable
			changeType = "deleted"
		}
		out = append(out, manifest.Chunk{
			Path:          cf.Path,
			OldPath:       cf.OldPath,
			Language:      lang,
			Kind:          string(parser.KindModule),
			ChangeType:    changeType,
			MappingStatus: status,
			MappingReason: "lines outside top-level AST nodes",
			Location:      loc,
			HunkLocations: []manifest.ChunkLocation{loc},
			DiffHunks:     []manifest.DiffHunk{dh},
		})
	}

	return out
}

func buildSubHunk(lines []manifest.DiffLine, isAdd bool) manifest.DiffHunk {
	if len(lines) == 0 {
		return manifest.DiffHunk{}
	}
	if isAdd {
		start := lines[0].NewLine
		end := lines[len(lines)-1].NewLine
		count := end - start + 1
		if count < len(lines) {
			count = len(lines)
		}
		return manifest.DiffHunk{
			Header:   fmt.Sprintf("@@ -0,0 +%d,%d @@", start, count),
			NewStart: start,
			NewCount: count,
			Lines:    lines,
		}
	}
	start := lines[0].OldLine
	end := lines[len(lines)-1].OldLine
	count := end - start + 1
	if count < len(lines) {
		count = len(lines)
	}
	return manifest.DiffHunk{
		Header:   fmt.Sprintf("@@ -%d,%d +0,0 @@", start, count),
		OldStart: start,
		OldCount: count,
		Lines:    lines,
	}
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

// matchNode returns the innermost AST node overlapping [start, end], preferring methods over classes.
func matchNode(nodes []parser.ASTNode, start, end int) *parser.ASTNode {
	var best *parser.ASTNode
	bestSpan := 0
	for i := range nodes {
		n := &nodes[i]
		if n.EndLine < start || n.StartLine > end {
			continue
		}
		span := n.EndLine - n.StartLine
		if best == nil {
			best = n
			bestSpan = span
			continue
		}
		if n.Kind == parser.KindMethod && best.Kind == parser.KindClass {
			best = n
			bestSpan = span
			continue
		}
		if n.Kind == parser.KindClass && best.Kind == parser.KindMethod {
			continue
		}
		if span < bestSpan {
			best = n
			bestSpan = span
		}
	}
	return best
}

// touchedNodes returns the distinct innermost AST nodes touched by added lines in h,
// sorted by StartLine.
func touchedNodes(nodes []parser.ASTNode, h diff.Hunk) []parser.ASTNode {
	if len(nodes) == 0 {
		return nil
	}
	seen := map[string]parser.ASTNode{}
	for _, l := range h.Lines {
		if l.Type != diff.LineAdded || l.NewLine <= 0 {
			continue
		}
		n := matchNode(nodes, l.NewLine, l.NewLine)
		if n == nil {
			continue
		}
		key := fmt.Sprintf("%s|%s|%d", n.Kind, n.Symbol, n.StartLine)
		seen[key] = *n
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]parser.ASTNode, 0, len(seen))
	for _, n := range seen {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartLine != out[j].StartLine {
			return out[i].StartLine < out[j].StartLine
		}
		return out[i].EndLine > out[j].EndLine
	})
	return out
}

// deletedOldNodesInHunk returns old AST nodes touched by removed lines in h
// that no longer exist with the same (Kind, Symbol) in newAST.
func deletedOldNodesInHunk(oldAST, newAST parser.ParseResult, h diff.Hunk) []parser.ASTNode {
	if oldAST.HasError || len(oldAST.Nodes) == 0 {
		return nil
	}
	seen := map[string]parser.ASTNode{}
	for _, l := range h.Lines {
		if l.Type != diff.LineRemoved || l.OldLine <= 0 {
			continue
		}
		oldNode := matchNode(oldAST.Nodes, l.OldLine, l.OldLine)
		if oldNode == nil {
			continue
		}
		if findSameSymbol(newAST.Nodes, oldNode.Kind, oldNode.Symbol) != nil {
			continue
		}
		key := fmt.Sprintf("%s|%s|%d", oldNode.Kind, oldNode.Symbol, oldNode.StartLine)
		seen[key] = *oldNode
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]parser.ASTNode, 0, len(seen))
	for _, n := range seen {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartLine != out[j].StartLine {
			return out[i].StartLine < out[j].StartLine
		}
		return out[i].EndLine > out[j].EndLine
	})
	return out
}

// splitMixedHunkByAST splits a multi-node unified diff hunk into per-node chunks
// (covering both current newNodes and removed deletedNodes) while retaining
// neighboring context lines and absorbing blank separator lines cleanly.
func splitMixedHunkByAST(cf git.ChangedFile, lang string, h diff.Hunk, newNodes, deletedNodes []parser.ASTNode, oldAST parser.ParseResult) []manifest.Chunk {
	totalSlots := len(newNodes) + len(deletedNodes)
	if totalSlots == 0 || (len(newNodes) <= 1 && len(deletedNodes) == 0) || len(h.Lines) == 0 {
		return nil
	}

	// Unified slot indices:
	//   0 .. len(newNodes)-1              -> newNodes (exact, current)
	//   len(newNodes) .. totalSlots-1     -> deletedNodes (unavailable, old)
	owner := make([]int, len(h.Lines))
	for i := range owner {
		owner[i] = -1
	}

	findNewIdx := func(lineNum int) int {
		for idx, n := range newNodes {
			if lineNum >= n.StartLine && lineNum <= n.EndLine {
				return idx
			}
		}
		return -1
	}
	findDeletedIdx := func(kind parser.NodeKind, symbol string, startLine int) int {
		for idx, n := range deletedNodes {
			if n.Kind == kind && n.Symbol == symbol && n.StartLine == startLine {
				return len(newNodes) + idx
			}
		}
		return -1
	}
	findNewIdxBySymbol := func(kind parser.NodeKind, symbol string) int {
		if symbol == "" {
			return -1
		}
		for idx, n := range newNodes {
			if n.Kind == kind && n.Symbol == symbol {
				return idx
			}
		}
		return -1
	}

	// Pass 1: assign lines with NewLine to newNodes.
	for i, l := range h.Lines {
		if l.NewLine > 0 {
			owner[i] = findNewIdx(l.NewLine)
		}
	}

	// Pass 2: assign removed lines to deletedNodes (or matching symbol in newNodes).
	if !oldAST.HasError && len(oldAST.Nodes) > 0 {
		for i, l := range h.Lines {
			if l.Type != diff.LineRemoved || owner[i] != -1 || l.OldLine <= 0 {
				continue
			}
			oldNode := matchNode(oldAST.Nodes, l.OldLine, l.OldLine)
			if oldNode == nil {
				continue
			}
			if slot := findDeletedIdx(oldNode.Kind, oldNode.Symbol, oldNode.StartLine); slot >= 0 {
				owner[i] = slot
				continue
			}
			if slot := findNewIdxBySymbol(oldNode.Kind, oldNode.Symbol); slot >= 0 {
				owner[i] = slot
			}
		}
	}

	// Pass 3: propagate owner to remaining removed lines from nearest assigned neighbor.
	for i, l := range h.Lines {
		if l.Type != diff.LineRemoved || owner[i] != -1 {
			continue
		}
		for j := i + 1; j < len(h.Lines); j++ {
			if owner[j] != -1 {
				owner[i] = owner[j]
				break
			}
			if h.Lines[j].Type == diff.LineContext && stringsTrimEmpty(h.Lines[j].Code) {
				break
			}
		}
		if owner[i] == -1 {
			for j := i - 1; j >= 0; j-- {
				if owner[j] != -1 {
					owner[i] = owner[j]
					break
				}
			}
		}
	}

	// Pass 4: absorb unassigned blank changed lines into nearest preceding/following slot
	// so blank separator lines don't create noisy empty fallback chunks (zero lines dropped).
	for i, l := range h.Lines {
		if owner[i] != -1 || l.Type == diff.LineContext || !stringsTrimEmpty(l.Code) {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			if owner[j] != -1 {
				owner[i] = owner[j]
				break
			}
		}
		if owner[i] == -1 {
			for j := i + 1; j < len(h.Lines); j++ {
				if owner[j] != -1 {
					owner[i] = owner[j]
					break
				}
			}
		}
	}

	oldPath := cf.OldPath
	if oldPath == "" {
		oldPath = cf.Path
	}

	var out []manifest.Chunk
	for slot := 0; slot < totalSlots; slot++ {
		var lines []manifest.DiffLine
		hasChange := false
		for i, l := range h.Lines {
			if owner[i] != slot {
				continue
			}
			if l.Type != diff.LineContext {
				hasChange = true
			}
			lines = append(lines, toManifestLine(l))
		}
		if !hasChange || len(lines) == 0 {
			continue
		}
		dh := buildMixedSubHunk(lines)

		if slot < len(newNodes) {
			n := newNodes[slot]
			loc := manifest.ChunkLocation{
				New: &manifest.SourceLocation{Path: cf.Path, StartLine: n.StartLine, EndLine: n.EndLine},
			}
			if len(oldAST.Nodes) > 0 && !oldAST.HasError {
				if oldNode := findSameSymbol(oldAST.Nodes, n.Kind, n.Symbol); oldNode != nil {
					loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine}
				}
			}
			astLoc := loc
			out = append(out, manifest.Chunk{
				Path:          cf.Path,
				OldPath:       cf.OldPath,
				Language:      lang,
				Kind:          string(n.Kind),
				Symbol:        n.Symbol,
				ChangeType:    cf.ChangeType,
				MappingStatus: manifest.MappingExact,
				Location:      loc,
				ASTLocation:   &astLoc,
				HunkLocations: []manifest.ChunkLocation{loc},
				DiffHunks:     []manifest.DiffHunk{dh},
			})
		} else {
			oldNode := deletedNodes[slot-len(newNodes)]
			loc := manifest.ChunkLocation{
				Old: &manifest.SourceLocation{Path: oldPath, StartLine: oldNode.StartLine, EndLine: oldNode.EndLine},
			}
			astLoc := loc
			out = append(out, manifest.Chunk{
				Path:          cf.Path,
				OldPath:       cf.OldPath,
				Language:      lang,
				Kind:          string(oldNode.Kind),
				Symbol:        oldNode.Symbol,
				ChangeType:    "deleted",
				MappingStatus: manifest.MappingUnavailable,
				MappingReason: "removed AST node has no current source location",
				Location:      loc,
				ASTLocation:   &astLoc,
				HunkLocations: []manifest.ChunkLocation{loc},
				DiffHunks:     []manifest.DiffHunk{dh},
			})
		}
	}

	// Preserve any non-empty changed lines that didn't map to any slot.
	var leftover []manifest.DiffLine
	for i, l := range h.Lines {
		if owner[i] == -1 && l.Type != diff.LineContext {
			leftover = append(leftover, toManifestLine(l))
		}
	}
	if len(leftover) > 0 {
		dh := buildMixedSubHunk(leftover)
		loc := manifest.ChunkLocation{}
		if dh.OldStart > 0 && dh.OldCount > 0 {
			loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: dh.OldStart, EndLine: dh.OldStart + dh.OldCount - 1}
		}
		if dh.NewStart > 0 && dh.NewCount > 0 {
			loc.New = &manifest.SourceLocation{Path: cf.Path, StartLine: dh.NewStart, EndLine: dh.NewStart + dh.NewCount - 1}
		}
		out = append(out, manifest.Chunk{
			Path:          cf.Path,
			OldPath:       cf.OldPath,
			Language:      lang,
			Kind:          string(parser.KindHunk),
			ChangeType:    cf.ChangeType,
			MappingStatus: manifest.MappingFallback,
			MappingReason: "changed lines outside matched AST nodes",
			Location:      loc,
			HunkLocations: []manifest.ChunkLocation{loc},
			DiffHunks:     []manifest.DiffHunk{dh},
		})
	}

	return out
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
		Header:   fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldMin, oldCount, newMin, newCount),
		OldStart: oldMin,
		OldCount: oldCount,
		NewStart: newMin,
		NewCount: newCount,
		Lines:    lines,
	}
}

func stringsTrimEmpty(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\r' {
			return false
		}
	}
	return true
}

func findSameSymbol(nodes []parser.ASTNode, kind parser.NodeKind, symbol string) *parser.ASTNode {
	if symbol == "" {
		return nil
	}
	for i := range nodes {
		if nodes[i].Kind == kind && nodes[i].Symbol == symbol {
			return &nodes[i]
		}
	}
	return nil
}

func hunkChunkLocation(cf git.ChangedFile, h diff.Hunk) manifest.ChunkLocation {
	var loc manifest.ChunkLocation
	if h.OldStart > 0 && h.OldCount > 0 {
		oldPath := cf.OldPath
		if oldPath == "" {
			oldPath = cf.Path
		}
		loc.Old = &manifest.SourceLocation{
			Path:      oldPath,
			StartLine: h.OldStart,
			EndLine:   h.OldStart + h.OldCount - 1,
		}
	}
	if cf.ChangeType != "deleted" && h.NewStart > 0 && h.NewCount > 0 {
		loc.New = &manifest.SourceLocation{
			Path:      cf.Path,
			StartLine: h.NewStart,
			EndLine:   h.NewStart + h.NewCount - 1,
		}
	}
	return loc
}

func fileFallbackLocation(cf git.ChangedFile) manifest.ChunkLocation {
	var loc manifest.ChunkLocation
	if cf.ChangeType != "added" && (cf.OldPath != "" || cf.Path != "") {
		oldPath := cf.OldPath
		if oldPath == "" {
			oldPath = cf.Path
		}
		loc.Old = &manifest.SourceLocation{Path: oldPath, StartLine: 1, EndLine: 1}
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
			if b.Old.StartLine < out.Old.StartLine {
				out.Old.StartLine = b.Old.StartLine
			}
			if b.Old.EndLine > out.Old.EndLine {
				out.Old.EndLine = b.Old.EndLine
			}
		}
	}
	if b.New != nil {
		if out.New == nil {
			cp := *b.New
			out.New = &cp
		} else {
			if b.New.StartLine < out.New.StartLine {
				out.New.StartLine = b.New.StartLine
			}
			if b.New.EndLine > out.New.EndLine {
				out.New.EndLine = b.New.EndLine
			}
		}
	}
	return out
}

func toManifestHunk(h diff.Hunk) manifest.DiffHunk {
	lines := make([]manifest.DiffLine, 0, len(h.Lines))
	for _, l := range h.Lines {
		lines = append(lines, toManifestLine(l))
	}
	return manifest.DiffHunk{
		Header:   h.Header,
		OldStart: h.OldStart,
		OldCount: h.OldCount,
		NewStart: h.NewStart,
		NewCount: h.NewCount,
		Lines:    lines,
	}
}

func toManifestLine(l diff.Line) manifest.DiffLine {
	return manifest.DiffLine{
		Type:    string(l.Type),
		OldLine: l.OldLine,
		NewLine: l.NewLine,
		Code:    l.Code,
	}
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

func chunkSortLine(c manifest.Chunk) int {
	return chunkStartLine(c)
}
