//go:build cgo

package treesitter

import (
	"context"
	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/vbnetgrammar"
	"path/filepath"
	"strings"
)

// VB.NET extraction is syntax-only; overload binding and partial type merging are not evidence.
type VBNetAdapter struct{}

func NewVBNet() *VBNetAdapter              { return &VBNetAdapter{} }
func (*VBNetAdapter) Language() string     { return "vbnet" }
func (*VBNetAdapter) Extensions() []string { return []string{".vb", ".bas", ".cls"} }
func (*VBNetAdapter) Supports(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".vb", ".bas", ".cls":
		return true
	}
	return false
}
func (*VBNetAdapter) Profile() parser.Profile {
	return parser.NewProfile("vbnet", "treesitter:vbnet:v1", false)
}
func (*VBNetAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, vbnetgrammar.GetLanguage(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	pf := graph.ParsedFile{Language: "vbnet", FileTokens: computeFileTokens(content)}
	for _, typ := range []struct{ node, kind string }{{"namespace_declaration", "namespace"}, {"class_declaration", "class"}, {"module_declaration", "module"}, {"structure_declaration", "struct"}, {"interface_declaration", "interface"}, {"method_declaration", "method"}} {
		for _, n := range findDescendants(root, typ.node) {
			name := nodeText(n.ChildByFieldName("name"), content)
			if name == "" {
				continue
			}
			r := nodeRange(n)
			pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "vbnet", Kind: typ.kind, Name: name, QualifiedName: name, Range: r, StableKey: typ.kind + ":vbnet:" + strings.ToLower(name) + ":" + fmtInt(r.StartLine)})
		}
	}
	for _, n := range findDescendants(root, "imports_statement") {
		name := nodeText(n.ChildByFieldName("namespace"), content)
		if name != "" {
			pf.Imports = append(pf.Imports, name)
			pf.References = append(pf.References, graph.Reference{Kind: "import", Name: name, QualifiedName: name, Range: nodeRange(n)})
		}
	}
	for _, typ := range []string{"invocation_expression", "call_statement"} {
		for _, n := range findDescendants(root, typ) {
			callee := n.ChildByFieldName("function")
			if callee == nil {
				callee = n.ChildByFieldName("name")
			}
			name := nodeText(callee, content)
			if name != "" {
				pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(n)})
			}
		}
	}
	return pf, nil
}
