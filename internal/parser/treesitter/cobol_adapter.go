//go:build cgo

package treesitter

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/cobolgrammar"
	sitter "github.com/smacker/go-tree-sitter"
)

// COBOLAdapter extracts bounded declaration and explicit procedure evidence.
// It does not infer dialect semantics or dynamic CALL destinations.
type COBOLAdapter struct{}

func NewCOBOL() *COBOLAdapter              { return &COBOLAdapter{} }
func (*COBOLAdapter) Language() string     { return "cobol" }
func (*COBOLAdapter) Extensions() []string { return []string{".cob", ".cbl", ".cpy"} }
func (*COBOLAdapter) Supports(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cob", ".cbl", ".cpy":
		return true
	}
	return false
}
func (*COBOLAdapter) Profile() parser.Profile {
	return parser.NewProfile("cobol", "treesitter:cobol:v1", false)
}

func (*COBOLAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, cobolgrammar.GetLanguage(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	pf := graph.ParsedFile{Language: "cobol", FileTokens: computeFileTokens(content)}
	add := func(n *sitter.Node, kind, name string) {
		name = strings.TrimSpace(name)
		if name == "" || strings.ContainsAny(name, "\r\n") {
			return
		}
		rng := nodeRange(n)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "cobol", Kind: kind, Name: name, QualifiedName: name, Range: rng, StableKey: kind + ":cobol:" + strings.ToUpper(name) + ":" + fmtInt(rng.StartLine)})
	}
	for _, typ := range []struct{ node, kind string }{{"program_name", "program"}, {"section_header", "section"}, {"paragraph_header", "paragraph"}} {
		for _, n := range findDescendants(root, typ.node) {
			name := nodeText(n, content)
			if typ.kind == "program" {
				name = strings.TrimSpace(name)
			}
			name = strings.TrimSuffix(name, ".")
			if child := n.ChildByFieldName("name"); child != nil {
				name = nodeText(child, content)
			}
			if name == "" {
				name = firstNamedText(n, content)
			}
			add(n, typ.kind, name)
		}
	}
	for _, n := range findDescendants(root, "copy_statement") {
		book := n.ChildByFieldName("book")
		name := nodeText(book, content)
		if name != "" {
			pf.Imports = append(pf.Imports, name)
			pf.References = append(pf.References, graph.Reference{Kind: "import", Name: name, QualifiedName: name, Range: nodeRange(book)})
		}
	}
	for _, n := range findDescendants(root, "call_statement") {
		callee := n.ChildByFieldName("x")
		if callee == nil || callee.Type() != "string" {
			continue
		}
		name := strings.Trim(nodeText(callee, content), "\"'")
		if name != "" {
			pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(callee)})
		}
	}
	for _, n := range findDescendants(root, "perform_statement_call_proc") {
		procedure := n.ChildByFieldName("procedure")
		labels := findDescendants(procedure, "label")
		if len(labels) == 0 {
			continue
		}
		label := labels[0]
		name := nodeText(label, content)
		if name != "" {
			pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(label)})
		}
	}
	return pf, nil
}

func firstNamedText(n *sitter.Node, content []byte) string {
	if n == nil || n.NamedChildCount() == 0 {
		return ""
	}
	return nodeText(n.NamedChild(0), content)
}

func fmtInt(n int) string { return strconv.Itoa(n) }
