//go:build cgo

package treesitter

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/pascalgrammar"
	sitter "github.com/smacker/go-tree-sitter"
)

// PascalAdapter extracts declaration and syntax-proven call evidence. It does
// not evaluate dialect extensions or guess targets across units.
type PascalAdapter struct{}

func NewPascal() *PascalAdapter             { return &PascalAdapter{} }
func (*PascalAdapter) Language() string     { return "pascal" }
func (*PascalAdapter) Extensions() []string { return []string{".pas", ".dpr", ".dpk", ".lpr"} }
func (*PascalAdapter) Supports(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pas", ".dpr", ".dpk", ".lpr":
		return true
	default:
		return false
	}
}
func (*PascalAdapter) Profile() parser.Profile {
	return parser.NewProfile("pascal", "treesitter:pascal:v1", false)
}

func (*PascalAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, pascalgrammar.GetLanguage(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	pf := graph.ParsedFile{Language: "pascal", FileTokens: computeFileTokens(content)}
	for _, n := range findDescendants(root, "declUses") {
		for _, module := range findDescendants(n, "moduleName") {
			name := nodeText(module, content)
			if name != "" {
				pf.Imports = append(pf.Imports, name)
				pf.References = append(pf.References, graph.Reference{Kind: "import", Name: name, QualifiedName: name, Range: nodeRange(module)})
			}
		}
	}
	for _, n := range findDescendants(root, "declType") {
		nameNode := n.ChildByFieldName("name")
		name := pascalLastName(nameNode, content)
		if name == "" {
			continue
		}
		kind := "type"
		if len(findDescendants(n, "declClass")) > 0 {
			kind = "class"
		} else if len(findDescendants(n, "declIntf")) > 0 {
			kind = "interface"
		}
		rng := nodeRange(nameNode)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "pascal", Kind: kind, Name: name, QualifiedName: name, Range: rng, StableKey: fmt.Sprintf("%s:pascal:%s:%d:%d", kind, name, rng.StartLine, rng.StartCol)})
	}
	for _, n := range findDescendants(root, "declEnum") {
		nameNode := firstNamedChild(n, "identifier")
		if nameNode == nil {
			continue
		}
		name := nodeText(nameNode, content)
		rng := nodeRange(nameNode)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "pascal", Kind: "enum", Name: name, QualifiedName: name, Range: rng, StableKey: fmt.Sprintf("enum:pascal:%s:%d:%d", name, rng.StartLine, rng.StartCol)})
	}
	for _, n := range findDescendants(root, "declProc") {
		if pascalAncestor(n, "defProc") != nil {
			continue
		}
		nameNode := n.ChildByFieldName("name")
		name := pascalLastName(nameNode, content)
		if name == "" {
			continue
		}
		container := pascalContainer(n, content)
		qualified := name
		if container != "" && !strings.Contains(name, ".") {
			qualified = container + "." + name
		}
		rng := nodeRange(nameNode)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "pascal", Kind: "function", Name: name, QualifiedName: qualified, ContainerName: container, Range: rng, StableKey: fmt.Sprintf("func:pascal:%s:%d:%d", qualified, rng.StartLine, rng.StartCol)})
	}
	for _, n := range findDescendants(root, "exprCall") {
		entity := n.ChildByFieldName("entity")
		if entity == nil || entity.Type() != "identifier" {
			continue
		}
		name := nodeText(entity, content)
		if name != "" {
			pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(n)})
		}
	}
	return pf, nil
}

func pascalLastName(n *sitter.Node, content []byte) string {
	if n == nil {
		return ""
	}
	text := nodeText(n, content)
	if i := strings.LastIndexByte(text, '.'); i >= 0 {
		text = text[i+1:]
	}
	return strings.TrimSpace(text)
}

func pascalAncestor(n *sitter.Node, typ string) *sitter.Node {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Type() == typ {
			return p
		}
	}
	return nil
}

func pascalContainer(n *sitter.Node, content []byte) string {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Type() == "declClass" || p.Type() == "declIntf" {
			return pascalLastName(firstNamedChild(p, "identifier"), content)
		}
	}
	return ""
}
