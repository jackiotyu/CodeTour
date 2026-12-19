package diff

import (
	"fmt"
	"strconv"
	"strings"
)

// LineType classifies a line inside a unified diff hunk.
type LineType string

const (
	LineContext LineType = "context"
	LineAdded   LineType = "added"
	LineRemoved LineType = "removed"
)

// Line represents a single line inside a unified diff hunk with 1-indexed line numbers.
type Line struct {
	Type    LineType `json:"type"`
	OldLine int      `json:"old_line,omitempty"`
	NewLine int      `json:"new_line,omitempty"`
	Code    string   `json:"code"`
}

// Hunk represents a unified diff hunk.
type Hunk struct {
	Header   string `json:"header,omitempty"`
	OldStart int    `json:"old_start"`
	OldCount int    `json:"old_count"`
	NewStart int    `json:"new_start"`
	NewCount int    `json:"new_count"`
	Lines    []Line `json:"lines"`
}

// FileDiff represents the parsed diff for a single file.
type FileDiff struct {
	OldPath    string
	NewPath    string
	ChangeType string // added, modified, deleted, renamed
	IsBinary   bool
	Hunks      []Hunk
}

// Parse parses unified git diff output into structured FileDiff entries.
func Parse(raw string) ([]FileDiff, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")

	var files []FileDiff
	var cur *FileDiff
	var curHunk *Hunk
	var oldLine, newLine int
	inHeader := false

	flushHunk := func() {
		if cur != nil && curHunk != nil {
			cur.Hunks = append(cur.Hunks, *curHunk)
			curHunk = nil
		}
	}
	flushFile := func() {
		flushHunk()
		if cur != nil {
			files = append(files, *cur)
			cur = nil
		}
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		if strings.HasPrefix(line, "diff --git ") {
			flushFile()
			oldP, newP := parseDiffGitHeader(line)
			cur = &FileDiff{
				OldPath:    oldP,
				NewPath:    newP,
				ChangeType: "modified",
			}
			inHeader = true
			continue
		}
		if cur == nil {
			continue
		}

		if inHeader {
			switch {
			case strings.HasPrefix(line, "new file mode"):
				cur.ChangeType = "added"
				continue
			case strings.HasPrefix(line, "deleted file mode"):
				cur.ChangeType = "deleted"
				continue
			case strings.HasPrefix(line, "rename from "):
				cur.ChangeType = "renamed"
				cur.OldPath = unquotePath(strings.TrimPrefix(line, "rename from "))
				continue
			case strings.HasPrefix(line, "rename to "):
				cur.ChangeType = "renamed"
				cur.NewPath = unquotePath(strings.TrimPrefix(line, "rename to "))
				continue
			case strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ"):
				cur.IsBinary = true
				continue
			case line == "GIT binary patch":
				cur.IsBinary = true
				inHeader = false
				continue
			case strings.HasPrefix(line, "--- "):
				p := parseMarkerPath(strings.TrimPrefix(line, "--- "))
				if p == "/dev/null" {
					cur.ChangeType = "added"
					cur.OldPath = ""
				} else {
					cur.OldPath = p
				}
				continue
			case strings.HasPrefix(line, "+++ "):
				p := parseMarkerPath(strings.TrimPrefix(line, "+++ "))
				if p == "/dev/null" {
					cur.ChangeType = "deleted"
					cur.NewPath = ""
				} else {
					cur.NewPath = p
				}
				continue
			case strings.HasPrefix(line, "@@ "):
				inHeader = false
				// Fall through to hunk header handling.
			default:
				// index, similarity index, old mode, new mode, etc.
				continue
			}
		}

		if strings.HasPrefix(line, "@@ ") {
			flushHunk()
			h, err := parseHunkHeader(line)
			if err != nil {
				return nil, fmt.Errorf("parse hunk header %q: %w", line, err)
			}
			curHunk = &h
			oldLine = h.OldStart
			newLine = h.NewStart
			continue
		}

		if curHunk == nil {
			continue
		}

		if strings.HasPrefix(line, `\ No newline at end of file`) {
			continue
		}
		if line == "" {
			// Trailing newline after split or blank line without prefix.
			continue
		}

		switch line[0] {
		case ' ':
			curHunk.Lines = append(curHunk.Lines, Line{
				Type:    LineContext,
				OldLine: oldLine,
				NewLine: newLine,
				Code:    line[1:],
			})
			oldLine++
			newLine++
		case '+':
			curHunk.Lines = append(curHunk.Lines, Line{
				Type:    LineAdded,
				NewLine: newLine,
				Code:    line[1:],
			})
			newLine++
		case '-':
			curHunk.Lines = append(curHunk.Lines, Line{
				Type:    LineRemoved,
				OldLine: oldLine,
				Code:    line[1:],
			})
			oldLine++
		}
	}

	flushFile()
	return files, nil
}

func parseDiffGitHeader(line string) (string, string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	first, after, ok := readDiffToken(rest)
	if !ok {
		return "", ""
	}
	second, _, ok := readDiffToken(strings.TrimLeft(after, " "))
	if !ok {
		return "", ""
	}
	return stripPrefixAB(first, "a/"), stripPrefixAB(second, "b/")
}

func readDiffToken(s string) (token, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	if s[0] == '"' {
		var b strings.Builder
		b.WriteByte('"')
		escaped := false
		for i := 1; i < len(s); i++ {
			ch := s[i]
			b.WriteByte(ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				return unquotePath(b.String()), s[i+1:], true
			}
		}
		return unquotePath(b.String()), "", true
	}
	// Unquoted token may contain spaces in paths like "a/my file.ts b/my file.ts".
	// Look for the boundary " b/" when parsing the first token.
	if idx := strings.Index(s, " b/"); idx >= 0 {
		return s[:idx], s[idx+1:], true
	}
	if idx := strings.IndexByte(s, ' '); idx >= 0 {
		return s[:idx], s[idx+1:], true
	}
	return s, "", true
}

func parseMarkerPath(raw string) string {
	// Git may append a trailing tab on some diffs.
	if idx := strings.IndexByte(raw, '\t'); idx >= 0 {
		raw = raw[:idx]
	}
	raw = strings.TrimSpace(raw)
	if raw == "/dev/null" {
		return raw
	}
	p := unquotePath(raw)
	p = stripPrefixAB(p, "a/")
	p = stripPrefixAB(p, "b/")
	return p
}

func stripPrefixAB(p, prefix string) string {
	if strings.HasPrefix(p, prefix) {
		return strings.TrimPrefix(p, prefix)
	}
	return p
}

func unquotePath(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}

func parseHunkHeader(line string) (Hunk, error) {
	endIdx := strings.Index(line[3:], " @@")
	if endIdx < 0 {
		return Hunk{}, fmt.Errorf("missing closing @@")
	}
	spec := line[3 : 3+endIdx]
	parts := strings.Split(spec, " ")
	if len(parts) < 2 {
		return Hunk{}, fmt.Errorf("invalid range spec %q", spec)
	}
	oldStart, oldCount, err := parseRange(parts[0], '-')
	if err != nil {
		return Hunk{}, err
	}
	newStart, newCount, err := parseRange(parts[1], '+')
	if err != nil {
		return Hunk{}, err
	}
	return Hunk{
		Header:   line,
		OldStart: oldStart,
		OldCount: oldCount,
		NewStart: newStart,
		NewCount: newCount,
	}, nil
}

func parseRange(s string, prefix byte) (start, count int, err error) {
	if len(s) == 0 || s[0] != prefix {
		return 0, 0, fmt.Errorf("expected prefix %q in %q", prefix, s)
	}
	body := s[1:]
	if idx := strings.IndexByte(body, ','); idx >= 0 {
		start, err = strconv.Atoi(body[:idx])
		if err != nil {
			return 0, 0, err
		}
		count, err = strconv.Atoi(body[idx+1:])
		if err != nil {
			return 0, 0, err
		}
		return start, count, nil
	}
	start, err = strconv.Atoi(body)
	if err != nil {
		return 0, 0, err
	}
	return start, 1, nil
}
