//go:build cgo

package treesitter

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/cfmlgrammar"
)

// CFMLAdapter indexes mixed tag/script CFML syntax. Runtime dispatch, dynamic
// includes, component inheritance and expression-driven calls stay unresolved.
type CFMLAdapter struct{}

func NewCFML() *CFMLAdapter           { return &CFMLAdapter{} }
func (*CFMLAdapter) Language() string { return "cfml" }
func (*CFMLAdapter) Extensions() []string {
	return []string{".cfm", ".cfml", ".cfc", ".cfhtml", ".cfscript"}
}
func (*CFMLAdapter) Supports(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cfm", ".cfml", ".cfc", ".cfhtml", ".cfscript":
		return true
	}
	return false
}
func (*CFMLAdapter) Profile() parser.Profile {
	return parser.NewProfile("cfml", "treesitter:cfml:v1", false)
}

func (*CFMLAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, cfmlgrammar.CFML(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	pf := graph.ParsedFile{Language: "cfml", FileTokens: computeFileTokens(content)}
	for _, n := range findDescendants(root, "function_declaration") {
		name := nodeText(n.ChildByFieldName("name"), content)
		if name == "" {
			continue
		}
		rng := nodeRange(n)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "cfml", Kind: "function", Name: name, QualifiedName: name, Range: rng, StableKey: "func:cfml:" + strings.ToLower(name) + ":" + fmtInt(rng.StartLine)})
	}
	for _, n := range findDescendants(root, "cf_function_tag") {
		for _, attr := range findDescendants(n, "cf_attribute") {
			if nodeText(firstNamedChild(attr, "cf_attribute_name"), content) != "name" {
				continue
			}
			value := findDescendants(attr, "attribute_value")
			if len(value) == 0 {
				continue
			}
			name := nodeText(value[0], content)
			rng := nodeRange(n)
			if name != "" {
				pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "cfml", Kind: "function", Name: name, QualifiedName: name, Range: rng, StableKey: "func:cfml:" + strings.ToLower(name) + ":" + fmtInt(rng.StartLine)})
			}
		}
	}
	for _, n := range findDescendants(root, "include_statement") {
		for _, s := range findDescendants(n, "string") {
			name := strings.Trim(nodeText(s, content), "\"'")
			if name != "" {
				pf.Imports = append(pf.Imports, name)
				pf.References = append(pf.References, graph.Reference{Kind: "import", Name: name, QualifiedName: name, Range: nodeRange(s)})
			}
		}
	}
	for _, typ := range []string{"cf_tag", "cf_selfclose_tag"} {
		for _, n := range findDescendants(root, typ) {
			if !strings.Contains(strings.ToLower(nodeText(n, content)), "cfinclude") {
				continue
			}
			for _, s := range findDescendants(n, "attribute_value") {
				name := nodeText(s, content)
				if name != "" {
					pf.Imports = append(pf.Imports, name)
					pf.References = append(pf.References, graph.Reference{Kind: "import", Name: name, QualifiedName: name, Range: nodeRange(s)})
				}
			}
		}
	}
	for _, n := range findDescendants(root, "call_expression") {
		fn := n.ChildByFieldName("function")
		name := nodeText(fn, content)
		if name == "" || fn == nil {
			continue
		}
		pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(n)})
	}
	return pf, nil
}
