//go:build cgo

package treesitter

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter/bashgrammar"
)

// BashAdapter records declarations and literal command references. Shell
// expansion, aliases, functions from sourced files, and runtime PATH lookup
// remain unresolved by design.
type BashAdapter struct{}

func NewBash() *BashAdapter               { return &BashAdapter{} }
func (*BashAdapter) Language() string     { return "bash" }
func (*BashAdapter) Extensions() []string { return []string{".sh", ".bash"} }
func (*BashAdapter) Supports(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".sh" || ext == ".bash"
}
func (*BashAdapter) Profile() parser.Profile {
	return parser.NewProfile("bash", "treesitter:bash:v1", false)
}

func (*BashAdapter) Parse(ctx context.Context, path string, content []byte) (graph.ParsedFile, error) {
	root, err := parse(ctx, bashgrammar.GetLanguage(), content)
	if err != nil {
		return graph.ParsedFile{}, err
	}
	parsed := graph.ParsedFile{Language: "bash", FileTokens: computeFileTokens(content)}
	for _, fn := range findDescendants(root, "function_definition") {
		name := nodeText(childByFieldName(fn, "name"), content)
		if name == "" {
			continue
		}
		parsed.Symbols = append(parsed.Symbols, graph.Symbol{Language: "bash", Kind: "function", Name: name, QualifiedName: name, Range: nodeRange(fn), StableKey: "func:bash:" + name})
	}
	for _, command := range findDescendants(root, "command") {
		name := childByFieldName(command, "name")
		if name == nil {
			continue
		}
		commandName := childByFieldName(name, "name")
		if commandName == nil {
			commandName = name
		}
		value := nodeText(commandName, content)
		if value == "" {
			continue
		}
		parsed.References = append(parsed.References, graph.Reference{Kind: "call", Name: value, QualifiedName: value, Range: nodeRange(command)})
		if value == "source" || value == "." {
			if arg := command.NamedChild(1); arg != nil && (arg.Type() == "word" || arg.Type() == "string" || arg.Type() == "raw_string") {
				if spec, ok := bashLiteralSource(nodeText(arg, content)); ok {
					parsed.Imports = append(parsed.Imports, spec)
					parsed.References = append(parsed.References, graph.Reference{Kind: "import", Name: spec, QualifiedName: spec, Range: nodeRange(arg)})
				}
			}
		}
	}
	return parsed, nil
}

func bashLiteralSource(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "$`()\\") {
		return "", false
	}
	if len(raw) >= 2 && ((raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'')) {
		raw = raw[1 : len(raw)-1]
	}
	if raw == "" || strings.ContainsAny(raw, "\"'") {
		return "", false
	}
	return raw, true
}
