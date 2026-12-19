package golang

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"strings"

	"github.com/codetour/codetour/internal/parser"
)

// Parse parses Go source code using stdlib go/parser and extracts top-level AST nodes.
func Parse(filename string, src []byte) parser.ParseResult {
	fset := token.NewFileSet()
	file, err := goparser.ParseFile(fset, filename, src, goparser.ParseComments)
	if err != nil {
		return parser.ParseResult{
			HasError: true,
			ErrorMsg: err.Error(),
		}
	}

	var nodes []parser.ASTNode

	if file.Name != nil {
		pkgStart := fset.Position(file.Package).Line
		pkgEnd := fset.Position(file.Name.End()).Line
		if file.Doc != nil {
			if docLine := fset.Position(file.Doc.Pos()).Line; docLine < pkgStart {
				pkgStart = docLine
			}
		}
		nodes = append(nodes, parser.ASTNode{
			Kind:      parser.KindModule,
			Symbol:    "package " + file.Name.Name,
			StartLine: pkgStart,
			EndLine:   pkgEnd,
		})
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			start := fset.Position(d.Pos()).Line
			if d.Doc != nil {
				if docLine := fset.Position(d.Doc.Pos()).Line; docLine < start {
					start = docLine
				}
			}
			end := fset.Position(d.End()).Line
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := receiverTypeName(d.Recv.List[0].Type)
				nodes = append(nodes, parser.ASTNode{
					Kind:      parser.KindMethod,
					Symbol:    recv + "." + d.Name.Name,
					Parent:    recv,
					StartLine: start,
					EndLine:   end,
				})
			} else {
				nodes = append(nodes, parser.ASTNode{
					Kind:      parser.KindFunction,
					Symbol:    d.Name.Name,
					StartLine: start,
					EndLine:   end,
				})
			}

		case *ast.GenDecl:
			switch d.Tok {
			case token.IMPORT:
				start := fset.Position(d.Pos()).Line
				end := fset.Position(d.End()).Line
				nodes = append(nodes, parser.ASTNode{
					Kind:      parser.KindImport,
					Symbol:    "imports",
					StartLine: start,
					EndLine:   end,
				})

			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					start := fset.Position(ts.Pos()).Line
					end := fset.Position(ts.End()).Line
					if ts.Doc != nil {
						if docLine := fset.Position(ts.Doc.Pos()).Line; docLine < start {
							start = docLine
						}
					} else if len(d.Specs) == 1 {
						declStart := fset.Position(d.Pos()).Line
						if d.Doc != nil {
							if docLine := fset.Position(d.Doc.Pos()).Line; docLine < declStart {
								declStart = docLine
							}
						}
						if declStart < start {
							start = declStart
						}
						if declEnd := fset.Position(d.End()).Line; declEnd > end {
							end = declEnd
						}
					}
					kind := parser.KindType
					if _, isIface := ts.Type.(*ast.InterfaceType); isIface {
						kind = parser.KindInterface
					}
					nodes = append(nodes, parser.ASTNode{
						Kind:      kind,
						Symbol:    ts.Name.Name,
						StartLine: start,
						EndLine:   end,
					})
				}

			case token.VAR, token.CONST:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					names := make([]string, 0, len(vs.Names))
					for _, n := range vs.Names {
						names = append(names, n.Name)
					}
					start := fset.Position(vs.Pos()).Line
					end := fset.Position(vs.End()).Line
					if vs.Doc != nil {
						if docLine := fset.Position(vs.Doc.Pos()).Line; docLine < start {
							start = docLine
						}
					} else if len(d.Specs) == 1 {
						declStart := fset.Position(d.Pos()).Line
						if declStart < start {
							start = declStart
						}
						if declEnd := fset.Position(d.End()).Line; declEnd > end {
							end = declEnd
						}
					}
					nodes = append(nodes, parser.ASTNode{
						Kind:      parser.KindVariable,
						Symbol:    strings.Join(names, ", "),
						StartLine: start,
						EndLine:   end,
					})
				}
			}
		}
	}

	return parser.ParseResult{Nodes: nodes}
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	default:
		return ""
	}
}
