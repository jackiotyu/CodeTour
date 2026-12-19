package typescript

import (
	sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"

	"github.com/codetour/codetour/internal/parser"
)

// Parse parses TypeScript or TSX source code using Tree-sitter.
func Parse(src []byte, isTSX bool) parser.ParseResult {
	p := sitter.NewParser()
	defer p.Close()

	var lang *sitter.Language
	if isTSX {
		lang = sitter.NewLanguage(tree_sitter_typescript.LanguageTSX())
	} else {
		lang = sitter.NewLanguage(tree_sitter_typescript.LanguageTypescript())
	}
	if err := p.SetLanguage(lang); err != nil {
		return parser.ParseResult{
			HasError: true,
			ErrorMsg: err.Error(),
		}
	}

	tree := p.Parse(src, nil)
	if tree == nil {
		return parser.ParseResult{
			HasError: true,
			ErrorMsg: "tree-sitter returned nil tree",
		}
	}
	defer tree.Close()

	root := tree.RootNode()
	res := parser.ParseResult{}
	if root.HasError() {
		res.HasError = true
		res.ErrorMsg = "syntax error detected by tree-sitter"
		collectErrorRanges(root, &res.ErrorRanges)
	}

	count := root.NamedChildCount()
	for i := uint(0); i < count; i++ {
		child := root.NamedChild(i)
		if child == nil {
			continue
		}
		extractTopLevel(child, src, &res.Nodes)
	}

	return res
}

func collectErrorRanges(node *sitter.Node, ranges *[][2]int) {
	if node == nil {
		return
	}
	if node.IsError() || node.IsMissing() {
		start := int(node.StartPosition().Row) + 1
		end := int(node.EndPosition().Row) + 1
		*ranges = append(*ranges, [2]int{start, end})
		return
	}
	if !node.HasError() {
		return
	}
	count := node.ChildCount()
	for i := uint(0); i < count; i++ {
		collectErrorRanges(node.Child(i), ranges)
	}
}

func extractTopLevel(node *sitter.Node, src []byte, out *[]parser.ASTNode) {
	start := int(node.StartPosition().Row) + 1
	end := int(node.EndPosition().Row) + 1

	inner := node
	if node.Kind() == "export_statement" {
		decl := node.ChildByFieldName("declaration")
		if decl == nil {
			*out = append(*out, parser.ASTNode{
				Kind:      parser.KindModule,
				Symbol:    "exports",
				StartLine: start,
				EndLine:   end,
			})
			return
		}
		inner = decl
	}

	switch inner.Kind() {
	case "import_statement":
		*out = append(*out, parser.ASTNode{
			Kind:      parser.KindImport,
			Symbol:    "imports",
			StartLine: start,
			EndLine:   end,
		})

	case "function_declaration", "generator_function_declaration":
		name := childText(inner, "name", src)
		*out = append(*out, parser.ASTNode{
			Kind:      parser.KindFunction,
			Symbol:    name,
			StartLine: start,
			EndLine:   end,
		})

	case "class_declaration", "abstract_class_declaration":
		className := childText(inner, "name", src)
		*out = append(*out, parser.ASTNode{
			Kind:      parser.KindClass,
			Symbol:    className,
			StartLine: start,
			EndLine:   end,
		})
		body := inner.ChildByFieldName("body")
		if body != nil {
			extractClassMembers(body, className, src, out)
		}

	case "interface_declaration":
		*out = append(*out, parser.ASTNode{
			Kind:      parser.KindInterface,
			Symbol:    childText(inner, "name", src),
			StartLine: start,
			EndLine:   end,
		})

	case "type_alias_declaration", "enum_declaration":
		*out = append(*out, parser.ASTNode{
			Kind:      parser.KindType,
			Symbol:    childText(inner, "name", src),
			StartLine: start,
			EndLine:   end,
		})

	case "lexical_declaration", "variable_declaration":
		extractVariableDecl(inner, start, end, src, out)
	}
}

func extractClassMembers(body *sitter.Node, className string, src []byte, out *[]parser.ASTNode) {
	count := body.NamedChildCount()
	for i := uint(0); i < count; i++ {
		member := body.NamedChild(i)
		if member == nil {
			continue
		}
		mStart := int(member.StartPosition().Row) + 1
		mEnd := int(member.EndPosition().Row) + 1
		switch member.Kind() {
		case "method_definition":
			mName := childText(member, "name", src)
			sym := mName
			if className != "" && mName != "" {
				sym = className + "." + mName
			}
			*out = append(*out, parser.ASTNode{
				Kind:      parser.KindMethod,
				Symbol:    sym,
				Parent:    className,
				StartLine: mStart,
				EndLine:   mEnd,
			})
		case "public_field_definition":
			val := member.ChildByFieldName("value")
			if val != nil && (val.Kind() == "arrow_function" || val.Kind() == "function_expression") {
				mName := childText(member, "name", src)
				sym := mName
				if className != "" && mName != "" {
					sym = className + "." + mName
				}
				*out = append(*out, parser.ASTNode{
					Kind:      parser.KindMethod,
					Symbol:    sym,
					Parent:    className,
					StartLine: mStart,
					EndLine:   mEnd,
				})
			}
		}
	}
}

func extractVariableDecl(decl *sitter.Node, outerStart, outerEnd int, src []byte, out *[]parser.ASTNode) {
	count := decl.NamedChildCount()
	emitted := false
	for i := uint(0); i < count; i++ {
		child := decl.NamedChild(i)
		if child == nil || child.Kind() != "variable_declarator" {
			continue
		}
		name := childText(child, "name", src)
		val := child.ChildByFieldName("value")
		kind := parser.KindVariable
		if val != nil && (val.Kind() == "arrow_function" || val.Kind() == "function_expression") {
			kind = parser.KindFunction
		}
		*out = append(*out, parser.ASTNode{
			Kind:      kind,
			Symbol:    name,
			StartLine: outerStart,
			EndLine:   outerEnd,
		})
		emitted = true
	}
	if !emitted {
		*out = append(*out, parser.ASTNode{
			Kind:      parser.KindVariable,
			StartLine: outerStart,
			EndLine:   outerEnd,
		})
	}
}

func childText(node *sitter.Node, field string, src []byte) string {
	c := node.ChildByFieldName(field)
	if c == nil {
		return ""
	}
	return c.Utf8Text(src)
}
