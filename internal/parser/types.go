package parser

import (
	"path/filepath"
	"strings"
)

// NodeKind identifies the semantic category of an AST node or fallback chunk.
type NodeKind string

const (
	KindFunction  NodeKind = "function"
	KindMethod    NodeKind = "method"
	KindClass     NodeKind = "class"
	KindInterface NodeKind = "interface"
	KindType      NodeKind = "type"
	KindVariable  NodeKind = "variable"
	KindImport    NodeKind = "import"
	KindModule    NodeKind = "module"
	KindHunk      NodeKind = "hunk"
	KindFile      NodeKind = "file"
)

// ASTNode describes a top-level (or class-member) syntax unit with 1-indexed inclusive lines.
type ASTNode struct {
	Kind      NodeKind
	Symbol    string
	Parent    string
	StartLine int
	EndLine   int
}

// ParseResult holds extracted AST nodes and any syntax error ranges (1-indexed inclusive).
type ParseResult struct {
	Nodes       []ASTNode
	HasError    bool
	ErrorMsg    string
	ErrorRanges [][2]int
}

// DetectLanguage returns the canonical language identifier for a file path.
func DetectLanguage(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "javascript"
	case ".json":
		return "json"
	case ".md", ".markdown":
		return "markdown"
	case ".yaml", ".yml":
		return "yaml"
	case ".css", ".scss":
		return "css"
	case ".html", ".htm":
		return "html"
	case ".sh", ".bash", ".zsh":
		return "shell"
	default:
		return "text"
	}
}

// IsASTSupported returns true when CodeTour has a deterministic AST parser for the language.
func IsASTSupported(lang string) bool {
	return lang == "go" || lang == "typescript" || lang == "tsx"
}

// OverlapsError returns true if [start, end] intersects any syntax error range.
func (r ParseResult) OverlapsError(start, end int) bool {
	for _, er := range r.ErrorRanges {
		if start <= er[1] && end >= er[0] {
			return true
		}
	}
	return false
}
