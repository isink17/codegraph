//go:build cgo

package treesitter

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/luaugrammar"
	sitter "github.com/smacker/go-tree-sitter"
)

type LuauAdapter struct{}

func NewLuau() *LuauAdapter                 { return &LuauAdapter{} }
func (*LuauAdapter) Language() string       { return "luau" }
func (*LuauAdapter) Extensions() []string   { return []string{".luau"} }
func (*LuauAdapter) Supports(p string) bool { return strings.EqualFold(filepath.Ext(p), ".luau") }
func (*LuauAdapter) Profile() parser.Profile {
	return parser.NewProfile("luau", "treesitter:luau:v1", false)
}

func (*LuauAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	if err := ctx.Err(); err != nil {
		return graph.ParsedFile{}, err
	}
	p := sitter.NewParser()
	defer p.Close()
	p.SetLanguage(luaugrammar.GetLanguage())
	tree, err := p.ParseCtx(ctx, nil, content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	defer tree.Close()
	pf := graph.ParsedFile{Language: "luau", FileTokens: computeFileTokens(content)}
	root := tree.RootNode()
	declarations := append(findDescendants(root, "function_declaration"), findDescendants(root, "type_definition")...)
	for _, n := range declarations {
		// A recovery node does not prove the declaration it contains, but an
		// unrelated syntax error elsewhere must not erase valid declarations.
		if luauNodeInRecovery(n) {
			continue
		}
		name := childByFieldName(n, "name")
		kind, qname := "function", ""
		if n.Type() == "type_definition" {
			kind = "type"
			// Generic alias names are generic_type nodes; their first type
			// child is the declared identifier, not a parameter identifier.
			if name != nil && name.Type() == "generic_type" {
				name = name.NamedChild(0)
			}
			if name != nil && name.Type() == "identifier" {
				qname = nodeText(name, content)
			}
		} else {
			qname = luaDottedName(name, content)
			if name != nil && name.Type() == "method_index_expression" {
				kind = "method"
			}
		}
		if qname == "" {
			continue
		}
		qname = strings.ReplaceAll(qname, ":", ".")
		short, container := qname, ""
		if i := strings.LastIndexByte(qname, '.'); i >= 0 {
			short, container = qname[i+1:], qname[:i]
		}
		rng := nodeRange(n)
		sig := nodeText(n, content)
		if body := childByFieldName(n, "body"); body != nil {
			sig = strings.TrimSpace(string(content[n.StartByte():body.StartByte()]))
		}
		pf.Symbols = append(pf.Symbols, graph.Symbol{Language: "luau", Kind: kind, Name: short, QualifiedName: qname, ContainerName: container, Range: rng, Signature: sig, StableKey: kind + ":luau:" + qname + ":" + strconv.Itoa(rng.StartLine) + ":" + strconv.Itoa(rng.StartCol)})
	}
	if root.HasError() {
		return pf, nil
	}
	for _, call := range findDescendants(root, "function_call") {
		if luauNodeInRecovery(call) {
			continue
		}
		name := luaCallName(call, content)
		if name == "" {
			continue
		}
		pf.References = append(pf.References, graph.Reference{Kind: "call", Name: name, QualifiedName: name, Range: nodeRange(call)})
		if name != "require" {
			continue
		}
		args := luaArgs(childByFieldName(call, "arguments"))
		if len(args) != 1 {
			continue
		}
		arg := args[0]
		value, ok := luauRequireOperand(arg, content)
		if ok {
			pf.References = append(pf.References, graph.Reference{Kind: "require", Name: value, QualifiedName: value, Range: nodeRange(arg)})
		}
	}
	return pf, nil
}

func luauNodeInRecovery(n *sitter.Node) bool {
	for current := n; current != nil; current = current.Parent() {
		if current.IsError() || current.IsMissing() {
			return true
		}
	}
	return false
}

// This records syntax, never Instance identity or filesystem destinations.
// In particular GetService/WaitForChild/FindFirstChild, computed keys, asset
// IDs, aliases and interpolated strings supply no static path here.
func luauRequireOperand(n *sitter.Node, content []byte) (string, bool) {
	if n.Type() == "string" {
		raw := nodeText(n, content)
		if strings.HasPrefix(raw, "`") {
			return "", false
		}
		v, ok := luaLiteral(n, content)
		return v, ok && v != ""
	}
	name := luaDottedName(n, content)
	if strings.HasPrefix(name, "script.") && !strings.Contains(name, ":") {
		return name, true
	}
	return "", false
}
