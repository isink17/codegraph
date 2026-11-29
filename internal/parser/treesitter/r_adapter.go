//go:build cgo

package treesitter

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/rgrammar"
)

// RAdapter extracts only named functions and syntactically explicit calls.
// Dynamic evaluation, non-name call targets and package lookup remain unresolved.
type RAdapter struct{}

func NewR() *RAdapter                       { return &RAdapter{} }
func (*RAdapter) Language() string          { return "r" }
func (*RAdapter) Extensions() []string      { return []string{".r", ".R"} }
func (*RAdapter) Supports(path string) bool { return strings.EqualFold(filepath.Ext(path), ".r") }
func (*RAdapter) Profile() parser.Profile {
	return parser.NewProfile("r", "treesitter:r:v1", false)
}

func (*RAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, rgrammar.GetLanguage(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	pf := graph.ParsedFile{Language: "r", FileTokens: computeFileTokens(content)}
	for _, fn := range findDescendants(root, "function_definition") {
		nameNode := fn.Parent()
		if nameNode == nil || nameNode.Type() != "binary_operator" {
			continue
		}
		nameNode = nameNode.ChildByFieldName("lhs")
		name := nodeText(nameNode, content)
		if name == "" || nameNode.Type() != "identifier" {
			continue
		}
		rng := nodeRange(nameNode)
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "r", Kind: "function", Name: name, QualifiedName: name, Range: rng, StableKey: fmt.Sprintf("func:r:%s:%d:%d", name, rng.StartLine, rng.StartCol)})
	}
	for _, call := range findDescendants(root, "call") {
		fn := call.ChildByFieldName("function")
		if fn == nil || fn.Type() != "identifier" {
			continue
		}
		name := nodeText(fn, content)
		if name != "" {
			pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(call)})
		}
	}
	return pf, nil
}
