//go:build cgo

package treesitter

import (
	"context"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser/treesitter/luagrammar"
	"github.com/isink17/codegraph/internal/parser/treesitter/luaugrammar"
	sitter "github.com/smacker/go-tree-sitter"
)

const luauTyped = `export type Box<T> = {value: T}
local function identity<T>(value: T): T
  local count: number = 0b10
  count += 1
  return if count > 0 then value else value :: T
end
function Box:read(): number
  return 1
end
`

func luauTree(t *testing.T, src string) bool {
	t.Helper()
	p := sitter.NewParser()
	defer p.Close()
	p.SetLanguage(luaugrammar.GetLanguage())
	tree, err := p.ParseCtx(context.Background(), nil, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if tree.RootNode().HasError() {
		t.Log(tree.RootNode().String())
		return false
	}
	return true
}

func TestLuauTypedDeclarations(t *testing.T) {
	if !luauTree(t, luauTyped) {
		t.Fatal("typed Luau rejected")
	}
	a := NewLuau()
	if !a.Supports("MAIN.LUAU") || a.Supports("x.lua") || NewLua().Supports("x.luau") || a.Profile().EmitsCallEdges {
		t.Fatal("incorrect language capability")
	}
	p, err := a.Parse(context.Background(), "x.luau", []byte(luauTyped))
	if err != nil {
		t.Fatal(err)
	}
	if p.Language != "luau" || len(p.Symbols) != 3 {
		t.Fatalf("parsed = %+v", p)
	}
	want := map[string]graph.Position{
		"Box":      {StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 32},
		"identity": {StartLine: 2, StartCol: 1, EndLine: 6, EndCol: 4},
		"Box.read": {StartLine: 7, StartCol: 1, EndLine: 9, EndCol: 4},
	}
	for _, s := range p.Symbols {
		if s.Range != want[s.QualifiedName] || s.Signature == "" {
			t.Errorf("symbol = %+v, want range %+v", s, want[s.QualifiedName])
		}
	}
	// This is a dialect grammar, not the Lua adapter with another extension.
	lp := sitter.NewParser()
	defer lp.Close()
	lp.SetLanguage(luagrammar.GetLanguage())
	lt, err := lp.ParseCtx(context.Background(), nil, []byte(luauTyped))
	if err != nil {
		t.Fatal(err)
	}
	defer lt.Close()
	if !lt.RootNode().HasError() {
		t.Fatal("fixture does not distinguish Lua from Luau")
	}
}

func TestLuauRequireSyntaxOnly(t *testing.T) {
	src := "local n: number = 1\n" + `require("./module")
require(script.Parent.Shared)
require(script.Parent["Shared"])
require(game:GetService("ReplicatedStorage").Shared)
require(script:WaitForChild("Shared"))
require(alias.Shared)
require(1234)
require("a" .. "b")
require("a", "b")
require("a\nb")
require(` + "`a{n}`" + `)
obj.require("wrong")
local function run(require: any) require(script.Parent.Shared) end
`
	if !luauTree(t, src) {
		t.Fatal("test syntax rejected")
	}
	p, err := NewLuau().Parse(context.Background(), "x.luau", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, r := range p.References {
		if r.Kind == "require" {
			refs = append(refs, r.Name)
			if r.SymbolID != nil {
				t.Fatal("bound require")
			}
		}
	}
	// Even the shadowed spelling is only a syntactic reference, never an import.
	if !reflect.DeepEqual(refs, []string{"./module", "script.Parent.Shared", "script.Parent.Shared"}) || len(p.Imports) != 0 || len(p.Edges) != 0 {
		t.Fatalf("unsafe require evidence: %+v", p)
	}
	broken, err := NewLuau().Parse(context.Background(), "x.luau", []byte("local x: = require(script.Parent.Shared)"))
	if err != nil || len(broken.Symbols)+len(broken.References)+len(broken.Edges) != 0 {
		t.Fatalf("recovery emitted evidence: %+v %v", broken, err)
	}
	mixed, err := NewLuau().Parse(context.Background(), "x.luau", []byte("function valid() end\nlocal x: = require(script.Parent.Shared)\n"))
	if err != nil || len(mixed.Symbols) != 1 || mixed.Symbols[0].QualifiedName != "valid" {
		t.Fatalf("unrelated recovery erased valid evidence: %+v %v", mixed, err)
	}
}

func TestLuauRealRepositoryAndLifecycle(t *testing.T) {
	b, err := os.ReadFile("luau/ifelseexpr.luau")
	if err != nil {
		t.Fatal(err)
	}
	if !luauTree(t, string(b)) {
		t.Fatal("upstream conformance fixture rejected")
	}
	a := NewLuau()
	want, err := a.Parse(context.Background(), "x.luau", b)
	if err != nil || len(want.Symbols) < 5 {
		t.Fatalf("fixture symbols: %+v %v", want, err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				got, err := a.Parse(context.Background(), "x.luau", b)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Error("concurrent parse changed graph")
				}
			}
		}()
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Parse(ctx, "x.luau", b); err == nil {
		t.Fatal("cancelled parse succeeded")
	}
	if _, err := a.Parse(context.Background(), "x.luau", b); err != nil {
		t.Fatal(err)
	}
}

func TestLuauScannerStateIsolation(t *testing.T) {
	var wg sync.WaitGroup
	for level := range 8 {
		eq := strings.Repeat("=", level)
		src := "--[" + eq + "[ comment ]" + eq + "]\nlocal text: string = [" + eq + "[payload]x]" + eq + "]\nlocal function read(): string return text end\n"
		if !luauTree(t, src) {
			t.Fatal("scanner fixture rejected")
		}
		want, err := NewLuau().Parse(context.Background(), "x.luau", []byte(src))
		if err != nil || len(want.Symbols) != 1 {
			t.Fatalf("fixture: %+v %v", want, err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 30 {
				got, err := NewLuau().Parse(context.Background(), "x.luau", []byte(src))
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Error("scanner state crossed parser instances")
				}
			}
		}()
	}
	wg.Wait()
}
