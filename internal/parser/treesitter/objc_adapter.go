//go:build cgo

package treesitter

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/objcgrammar"
	sitter "github.com/smacker/go-tree-sitter"
)

// ObjCAdapter records declarations and syntactically explicit call references.
// Objective-C selector dispatch is dynamic and is therefore not promoted to
// call edges by this bounded adapter.
type ObjCAdapter struct{}

func NewObjC() *ObjCAdapter               { return &ObjCAdapter{} }
func (*ObjCAdapter) Language() string     { return "objc" }
func (*ObjCAdapter) Extensions() []string { return []string{".m", ".mm"} }
func (*ObjCAdapter) Supports(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".m" || ext == ".mm"
}
func (*ObjCAdapter) Profile() parser.Profile {
	return parser.NewProfile("objc", "treesitter:objc:v1", false)
}

func (*ObjCAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, objcgrammar.GetLanguage(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	pf := graph.ParsedFile{Language: "objc", FileTokens: computeFileTokens(content)}
	for _, typ := range []string{"preproc_include", "module_import"} {
		for _, n := range findDescendants(root, typ) {
			pathNode := n.ChildByFieldName("path")
			name := strings.Trim(nodeText(pathNode, content), "\"<>")
			if name == "" {
				continue
			}
			pf.Imports = append(pf.Imports, name)
			pf.References = append(pf.References, graph.Reference{Kind: "import", Name: name, QualifiedName: name, Range: nodeRange(pathNode)})
		}
	}
	for _, n := range findDescendants(root, "function_definition") {
		decl := n.ChildByFieldName("declarator")
		name := objcDeclaratorName(decl, content)
		if name == "" {
			continue
		}
		rng := nodeRange(decl)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "objc", Kind: "function", Name: name, QualifiedName: name, Range: rng, StableKey: fmt.Sprintf("func:objc:%s:%d:%d", name, rng.StartLine, rng.StartCol)})
	}
	for _, n := range findDescendants(root, "method_definition") {
		if directNamedCount(n, "identifier") != 1 {
			continue // multi-part selectors need selector identity, not one segment
		}
		nameNode := firstNamedChild(n, "identifier")
		if nameNode == nil {
			continue
		}
		name := nodeText(nameNode, content)
		if name == "" {
			continue
		}
		owner := objcEnclosingClass(n, content)
		qualified := name
		if owner != "" {
			qualified = owner + "." + name
		}
		rng := nodeRange(nameNode)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "objc", Kind: "method", Name: name, QualifiedName: qualified, ContainerName: owner, Range: rng, StableKey: fmt.Sprintf("method:objc:%s:%d:%d", qualified, rng.StartLine, rng.StartCol)})
	}
	for _, n := range findDescendants(root, "call_expression") {
		fn := n.ChildByFieldName("function")
		if fn == nil || fn.Type() != "identifier" {
			continue
		}
		if name := nodeText(fn, content); name != "" {
			pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(n)})
		}
	}
	for _, n := range findDescendants(root, "message_expression") {
		if directFieldCount(n, "method") != 1 {
			continue // ambiguous multi-part selector; keep it unresolved
		}
		method := n.ChildByFieldName("method")
		if method == nil || method.Type() != "identifier" {
			continue
		}
		if name := nodeText(method, content); name != "" {
			pf.References = append(pf.References, graph.Reference{Kind: "message", Name: name, QualifiedName: name, Range: nodeRange(n)})
		}
	}
	return pf, nil
}

func directNamedCount(n *sitter.Node, typ string) int {
	count := 0
	if n == nil {
		return count
	}
	for i := 0; i < int(n.NamedChildCount()); i++ {
		if n.NamedChild(i).Type() == typ {
			count++
		}
	}
	return count
}

func directFieldCount(n *sitter.Node, field string) int {
	count := 0
	if n == nil {
		return count
	}
	for i := 0; i < int(n.ChildCount()); i++ {
		if n.FieldNameForChild(i) == field {
			count++
		}
	}
	return count
}

func objcDeclaratorName(n *sitter.Node, content []byte) string {
	for n != nil {
		if n.Type() == "identifier" {
			return nodeText(n, content)
		}
		n = n.ChildByFieldName("declarator")
	}
	return ""
}

func firstNamedChild(n *sitter.Node, typ string) *sitter.Node {
	if n == nil {
		return nil
	}
	for i := 0; i < int(n.NamedChildCount()); i++ {
		child := n.NamedChild(i)
		if child.Type() == typ {
			return child
		}
	}
	return nil
}

func objcEnclosingClass(n *sitter.Node, content []byte) string {
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		if parent.Type() != "class_implementation" && parent.Type() != "class_interface" {
			continue
		}
		name := firstNamedChild(parent, "identifier")
		if name != nil {
			return nodeText(name, content)
		}
	}
	return ""
}
