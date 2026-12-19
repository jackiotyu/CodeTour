package internal_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const modulePrefix = "github.com/codetour/codetour/"

var allowedInternalImports = map[string][]string{
	"internal/diff":              {},
	"internal/parser":            {},
	"internal/schema":            {},
	"internal/parser/golang":     {"internal/parser"},
	"internal/parser/typescript": {"internal/parser"},
	"internal/git":               {"internal/diff"},
	"internal/manifest":          {"internal/git"},
	"internal/editor":            {"internal/manifest"},
	"internal/chunk": {
		"internal/diff",
		"internal/git",
		"internal/manifest",
		"internal/parser",
		"internal/parser/golang",
		"internal/parser/typescript",
	},
	"internal/tour":   {"internal/manifest", "internal/schema"},
	"internal/report": {"internal/editor", "internal/manifest", "internal/tour"},
	"internal/cli": {
		"internal/chunk",
		"internal/editor",
		"internal/git",
		"internal/manifest",
		"internal/report",
		"internal/schema",
		"internal/tour",
	},
}

func TestArchitectureBoundaries(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path")
	}
	repoRoot := filepath.Join(filepath.Dir(thisFile), "..")

	fset := token.NewFileSet()
	for _, rootDir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, rootDir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			pkgDir := filepath.ToSlash(filepath.Dir(rel))

			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", rel, err)
			}

			// Check encoding/json bans outside internal/schema.
			jsonAliases := map[string]bool{}
			for _, imp := range f.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if impPath == "encoding/json" {
					name := "json"
					if imp.Name != nil {
						name = imp.Name.Name
					}
					jsonAliases[name] = true
				}
				if strings.HasPrefix(impPath, modulePrefix+"internal/") {
					target := strings.TrimPrefix(impPath, modulePrefix)
					if allowed, known := allowedInternalImports[pkgDir]; known {
						if !slices.Contains(allowed, target) {
							t.Errorf("%s: disallowed internal import %q (allowed for %s: %v)", rel, target, pkgDir, allowed)
						}
					}
				}
			}

			if pkgDir != "internal/schema" && len(jsonAliases) > 0 {
				ast.Inspect(f, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					ident, ok := sel.X.(*ast.Ident)
					if !ok || !jsonAliases[ident.Name] {
						return true
					}
					if sel.Sel.Name == "Unmarshal" || sel.Sel.Name == "NewDecoder" {
						pos := fset.Position(sel.Pos())
						t.Errorf("%s:%d: use schema.DecodeStrictJSON instead of %s.%s", rel, pos.Line, ident.Name, sel.Sel.Name)
					}
					return true
				})
			}

			// Check os.OpenRoot & ValidateArtifactRelPath invariant for batch artifacts.
			if rel == "internal/tour/batch_summary.go" {
				var hasOpenRoot, hasValidateRelPath bool
				ast.Inspect(f, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					ident, ok := sel.X.(*ast.Ident)
					if !ok {
						return true
					}
					if ident.Name == "os" && sel.Sel.Name == "OpenRoot" {
						hasOpenRoot = true
					}
					if ident.Name == "manifest" && sel.Sel.Name == "ValidateArtifactRelPath" {
						hasValidateRelPath = true
					}
					if ident.Name == "os" && sel.Sel.Name == "ReadFile" {
						pos := fset.Position(sel.Pos())
						t.Errorf("%s:%d: must read batch artifacts via os.OpenRoot, not os.ReadFile", rel, pos.Line)
					}
					return true
				})
				if !hasOpenRoot {
					t.Errorf("%s: must use os.OpenRoot for batch artifact reads", rel)
				}
				if !hasValidateRelPath {
					t.Errorf("%s: must call manifest.ValidateArtifactRelPath for batch artifact paths", rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", rootDir, err)
		}
	}
}
