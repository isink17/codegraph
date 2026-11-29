//go:build cgo

package indexer

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/isink17/codegraph/internal/parser"
	goparser "github.com/isink17/codegraph/internal/parser/golang"
	tsparser "github.com/isink17/codegraph/internal/parser/treesitter"
	"github.com/isink17/codegraph/internal/query"
	"github.com/isink17/codegraph/internal/store"
)

// Full-index / incremental parity across BOTH directions of a uniqueness change
// (P22.12).
//
// P22.8 closed the "a declaration arrived" direction: a binding made while a
// name was unique is invalidated when a second declaration shows up. The other
// direction was still open, because the indexer derived the batch's names from
// the NEW parse only -- so a name a file STOPPED declaring appeared in no batch,
// and an edge that was unresolved *because* that declaration made the name
// ambiguous stayed unresolved forever while a fresh index of the same tree
// resolved it.
//
// The oracle here is the P22.8 semantic projection (SemanticGraphForTest): file
// paths, qualified names, strategies and confidences, never row ids. Every test
// compares an incrementally-updated database against a fresh index of the exact
// same final tree.

// tree is a repository's complete source content, keyed by repo-relative path.
type tree map[string]string

// lifecycleRepo drives the real indexer over a real temp tree.
type lifecycleRepo struct {
	ctx    context.Context
	root   string
	dbPath string
	store  *store.Store
	idx    *Indexer
	repoID int64
}

// Built on the tree-sitter adapters, which is why this file is cgo-only: the
// Python and C++ fixtures below need the adapters that actually emit call
// edges, the same reason cpp_callgraph_test.go carries the tag.
func lifecycleRegistry() *parser.Registry {
	return parser.NewRegistry(goparser.New(), tsparser.NewTypeScript(), tsparser.NewPython(), tsparser.NewCpp(), tsparser.NewJava(), tsparser.NewKotlin(), tsparser.NewRust(), tsparser.NewLua(), tsparser.NewScala(), tsparser.NewHCL(), tsparser.NewDart(), tsparser.NewVue(), tsparser.NewAstro(), tsparser.NewBash(), tsparser.NewR(), tsparser.NewObjC(), tsparser.NewPascal(), tsparser.NewCOBOL(), tsparser.NewCFML(), tsparser.NewVBNet())
}

func TestCppMetalAndCUDAExtensionsLifecycleParity(t *testing.T) {
	files := tree{
		"shaders/Main.metal": "struct VertexOut { float4 position [[position]]; };\nvoid shade() [[kernel]] { shaderStep(); }\nvoid shaderStep() {}\n",
		"cuda/kernel.cu":     "__device__ void deviceStep() {}\n__global__ void runKernel() { deviceStep(); }\nvoid launch() { runKernel<<<1, 1>>>(); }\n",
	}
	r := newLifecycleRepo(t, files)
	r.assertFreshParity(t, "initial index")
	if got := r.edgeState(t, "cuda/kernel.cu", "runKernel"); got == "<no edge>" {
		t.Fatal("CUDA kernel launch produced no call edge")
	}
	if got := r.edgeState(t, "shaders/Main.metal", "shaderStep"); got == "<no edge>" {
		t.Fatal("Metal function call produced no call edge")
	}
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	r.assertFreshParity(t, "no-op update")
	r.write(t, "cuda/kernel.cu", strings.Replace(files["cuda/kernel.cu"], "deviceStep", "deviceStep2", 1))
	r.update(t, "cuda/kernel.cu")
	r.assertFreshParity(t, "CUDA edit")
}

// Scala builds no cross-file call graph: a call whose only candidate is a same-named
// method elsewhere, or an overload in the same object, stays edgeless on every
// path, and overloads and a companion keep their symbols across updates.
// Dart builds no cross-file call graph: a bare call whose only candidate is a
// top-level function elsewhere, a same-class method call and a named
// constructor call stay edgeless and their references unbound on every path,
// while the declarations follow edits, renames and deletes.
func TestDartCallsStayEdgelessAndLifecycleParity(t *testing.T) {
	const caller = "import 'provider.dart';\nclass Caller {\n  void run() { target(); local(); Provider.make(); }\n  void local() {}\n}\n"
	r := newLifecycleRepo(t, tree{
		"lib/caller.dart":   caller,
		"lib/provider.dart": "void target() {}\nclass Provider {\n  Provider.make();\n}\n",
	})
	symbols := func(step string, want map[string]int) {
		t.Helper()
		got := map[string]int{}
		page, err := r.store.ExportSymbolsPage(r.ctx, r.repoID, 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range page {
			got[s.StableKey]++
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: symbols = %v, want %v", step, got, want)
		}
		for _, name := range []string{"target", "local", "Provider.make"} {
			if got := r.edgeState(t, "lib/caller.dart", name); got != "<no edge>" {
				t.Fatalf("%s: Dart call %s produced an edge = %s", step, name, got)
			}
			if got := r.refTarget(t, "lib/caller.dart", name); got != "" {
				t.Fatalf("%s: Dart reference %s bound to %q", step, name, got)
			}
		}
		r.assertFreshParity(t, step)
	}
	callerSymbols := map[string]int{"type:dart:Caller": 1, "func:dart:Caller.run": 1, "func:dart:Caller.local": 1}
	symbols("fresh", map[string]int{"type:dart:Caller": 1, "func:dart:Caller.run": 1, "func:dart:Caller.local": 1,
		"func:dart:target": 1, "type:dart:Provider": 1, "func:dart:Provider.make": 1})
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	r.write(t, "lib/provider.dart", "void renamed() {}\n")
	r.update(t, "lib/provider.dart")
	symbols("provider renamed", map[string]int{"type:dart:Caller": 1, "func:dart:Caller.run": 1, "func:dart:Caller.local": 1, "func:dart:renamed": 1})
	r.write(t, "lib/caller.dart", strings.Replace(caller, "void local() {}", "void local() { var x = ; }", 1))
	r.update(t, "lib/caller.dart")
	// A parse error drops every declaration that does not end before it.
	symbols("member broken", map[string]int{"func:dart:renamed": 1})
	r.write(t, "lib/caller.dart", caller)
	r.remove(t, "lib/provider.dart")
	r.update(t, "lib/caller.dart", "lib/provider.dart")
	symbols("provider deleted", callerSymbols)
}

// A Dart call proven by lexical scope binds to its own file's declaration on
// every path, and loses the binding when the declaration is renamed, a part
// directive makes the library span files, or the file stops parsing.
func TestDartLexicalCallLifecycleParity(t *testing.T) {
	const caller = `void helper() {}
void run() {
  int sq(int n) => n * n;
  sq(2);
  helper();
  missing();
}
`
	r := newLifecycleRepo(t, tree{
		"lib/caller.dart": caller,
		"lib/other.dart":  "void helper() {}\nvoid missing() {}\nvoid sq(int n) {}\n",
	})
	assertState := func(step, wantHelper, wantSq string) {
		t.Helper()
		if got := r.edgeState(t, "lib/caller.dart", "helper"); got != wantHelper {
			t.Fatalf("%s: helper edge = %q, want %q", step, got, wantHelper)
		}
		if got := r.edgeState(t, "lib/caller.dart", "sq"); got != wantSq {
			t.Fatalf("%s: sq edge = %q, want %q", step, got, wantSq)
		}
		if got := r.edgeState(t, "lib/caller.dart", "missing"); got != "<no edge>" {
			t.Fatalf("%s: unproven call gained an edge = %s", step, got)
		}
		if got := r.refTarget(t, "lib/caller.dart", "missing"); got != "" {
			t.Fatalf("%s: unproven reference bound to %q", step, got)
		}
		r.assertFreshParity(t, step)
	}
	helper := ` => lib/caller.dart:helper(function) [dart_lexical_function/high]`
	sq := ` => lib/caller.dart:sq(function) [dart_lexical_function/high]`
	assertState("fresh", helper, sq)
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	assertState("no-op", helper, sq)

	r.write(t, "lib/other.dart", "void helper() {}\nvoid helper2() {}\n")
	r.update(t, "lib/other.dart")
	assertState("other edited", helper, sq)

	r.write(t, "lib/caller.dart", strings.Replace(caller, "void helper() {}", "void renamed() {}", 1))
	r.update(t, "lib/caller.dart")
	assertState("top-level renamed", "<no edge>", sq)

	r.write(t, "lib/caller.dart", strings.Replace(caller, "int sq(", "int square(", 1))
	r.update(t, "lib/caller.dart")
	assertState("local renamed", helper, "<no edge>")

	r.write(t, "lib/caller.dart", "part 'more.dart';\n"+caller)
	r.update(t, "lib/caller.dart")
	assertState("part added", "<no edge>", " => lib/caller.dart:sq(function) [dart_lexical_function/high]")

	r.write(t, "lib/caller.dart", caller+"class {\n")
	r.update(t, "lib/caller.dart")
	assertState("parse error", "<no edge>", "<no edge>")

	r.write(t, "lib/caller.dart", caller)
	r.remove(t, "lib/other.dart")
	r.update(t, "lib/caller.dart", "lib/other.dart")
	assertState("other deleted", helper, sq)
	r.remove(t, "lib/caller.dart")
	r.update(t, "lib/caller.dart")
	r.assertFreshParity(t, "caller deleted")
}

func TestScalaCallsStayEdgelessAndLifecycleParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Caller.scala":   "package app\nobject Caller { def run(): Int = Provider.target(1) + local(1)\n  def local(x: Int): Int = x\n  def local(x: String): Int = 0 }\n",
		"Provider.scala": "package app\nclass Provider\nobject Provider { def target(x: Int): Int = x }\n",
	})
	for _, name := range []string{"Provider.target", "local"} {
		if got := r.edgeState(t, "Caller.scala", name); got != "<no edge>" {
			t.Fatalf("Scala call %s produced an edge = %s", name, got)
		}
	}
	symbols := func(step string, want map[string]int) {
		t.Helper()
		got := map[string]int{}
		page, err := r.store.ExportSymbolsPage(r.ctx, r.repoID, 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range page {
			got[s.StableKey]++
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: symbols = %v, want %v", step, got, want)
		}
	}
	callerSymbols := map[string]int{"object:scala:app.Caller": 1, "func:scala:app.Caller$.run": 1, "func:scala:app.Caller$.local": 2}
	symbols("fresh", map[string]int{"object:scala:app.Caller": 1, "func:scala:app.Caller$.run": 1, "func:scala:app.Caller$.local": 2,
		"type:scala:app.Provider": 1, "object:scala:app.Provider": 1, "func:scala:app.Provider$.target": 1})
	r.assertFreshParity(t, "fresh")
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	r.write(t, "Provider.scala", "package app\nobject Provider { def renamed(x: Int): Int = x }\n")
	r.update(t, "Provider.scala")
	symbols("provider renamed", map[string]int{"object:scala:app.Caller": 1, "func:scala:app.Caller$.run": 1, "func:scala:app.Caller$.local": 2,
		"object:scala:app.Provider": 1, "func:scala:app.Provider$.renamed": 1})
	r.assertFreshParity(t, "provider renamed")
	r.remove(t, "Provider.scala")
	r.update(t, "Provider.scala")
	symbols("provider deleted", callerSymbols)
	r.assertFreshParity(t, "provider deleted")
}

// A bare Scala call bound by lexical scope to a local def of the same file is
// resolved on every path and follows renames, shadowing, damage and deletes;
// a member call, a call on an object and a same-named member elsewhere never
// answer it.
func TestScalaLocalFunctionCallLifecycleParity(t *testing.T) {
	const caller = `package app
object Caller {
  def run(): Int = {
    def helper(x: Int): Int = x + 1
    helper(1) + local(1) + Provider.target(1)
  }
  def local(x: Int): Int = x
}
`
	r := newLifecycleRepo(t, tree{
		"Caller.scala":   caller,
		"Provider.scala": "package app\nobject Provider { def target(x: Int): Int = x }\n",
	})
	assertState := func(step, wantHelper string) {
		t.Helper()
		if got := r.edgeState(t, "Caller.scala", "helper"); got != wantHelper {
			t.Fatalf("%s: helper edge = %q, want %q", step, got, wantHelper)
		}
		for _, name := range []string{"local", "Provider.target"} {
			if got := r.edgeState(t, "Caller.scala", name); got != "<no edge>" {
				t.Fatalf("%s: unproven call %s gained an edge = %s", step, name, got)
			}
		}
		r.assertFreshParity(t, step)
	}
	bound := ` => Caller.scala:app.Caller.run.helper(function) [scala_local_function/high]`
	assertState("fresh", bound)
	if got := r.refTarget(t, "Caller.scala", "helper"); got != "app.Caller.run.helper" {
		t.Fatalf("fresh: helper reference bound to %q", got)
	}
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	assertState("no-op", bound)

	// A same-named member elsewhere neither steals nor drops the binding.
	r.write(t, "Provider.scala", "package app\nobject Provider { def target(x: Int): Int = x; def helper(x: Int): Int = 0 }\n")
	r.update(t, "Provider.scala")
	assertState("member helper added elsewhere", bound)

	edit := func(step, old, replacement, want string) {
		t.Helper()
		r.write(t, "Caller.scala", strings.Replace(caller, old, replacement, 1))
		r.update(t, "Caller.scala")
		assertState(step, want)
		r.write(t, "Caller.scala", caller)
		r.update(t, "Caller.scala")
		assertState(step+" restored", bound)
	}
	edit("local def renamed", "def helper(x: Int)", "def renamed(x: Int)", "<no edge>")
	edit("local def shifted down", "    def helper", "    val pad = 0\n\n    def helper", bound)
	edit("shadowed by a val", "    helper(1) +", "    val helper = (x: Int) => x\n    helper(1) +", "<no edge>")
	edit("wildcard import in scope", "    def helper", "    import Provider._\n    def helper", "<no edge>")
	edit("parse error", "  def local(x: Int): Int = x\n", "  def local(x: Int): Int = \n  val = 1\n", "<no edge>")
	edit("local def deleted", "    def helper(x: Int): Int = x + 1\n", "", "<no edge>")

	r.remove(t, "Provider.scala")
	r.update(t, "Provider.scala")
	assertState("provider deleted", bound)
	r.remove(t, "Caller.scala")
	r.update(t, "Caller.scala")
	r.assertFreshParity(t, "caller deleted")
}

// A call in a case guard never binds a def declared in that case's body, in
// braced, indented and catch forms, on every path.
func TestScalaCaseGuardLifecycleParity(t *testing.T) {
	const src = `object G {
  def f(y: Int): Boolean = y > 0
  def a(x: Int): Int = x match {
    case n if f(n) =>
      def f(y: Int): Boolean = false
      if (f(n)) 1 else 2
    case _ => 0
  }
  def c(x: Int): Int = try 1 catch {
    case e: Exception if f(x) =>
      def f(y: Int): Boolean = false
      if (f(x)) 1 else 2
  }
}
object H:
  def f(y: Int): Boolean = y > 0
  def b(x: Int): Int =
    x match
      case n if f(n) =>
        def f(y: Int): Boolean = false
        if f(n) then 1 else 2
      case _ => 0
`
	r := newLifecycleRepo(t, tree{"G.scala": src})
	calls := func(step string, want []string) {
		t.Helper()
		var got []string
		for _, line := range r.projection(t) {
			if strings.Contains(line, `-calls-> "f"`) {
				got = append(got, line)
			}
		}
		if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Fatalf("%s: f calls = %q, want %q", step, got, want)
		}
		r.assertFreshParity(t, step)
	}
	bodyOnly := []string{
		`edge G.scala:G.a -calls-> "f" => G.scala:G.a.f(function) [scala_local_function/high]`,
		`edge G.scala:G.c -calls-> "f" => G.scala:G.c.f(function) [scala_local_function/high]`,
		`edge G.scala:H.b -calls-> "f" => G.scala:H.b.f(function) [scala_local_function/high]`,
	}
	calls("fresh", bodyOnly)
	// With the body calls gone only guard calls remain, and none binds.
	r.write(t, "G.scala", strings.NewReplacer("if (f(n)) 1 else 2", "1", "if (f(x)) 1 else 2", "1", "if f(n) then 1 else 2", "1").Replace(src))
	r.update(t, "G.scala")
	calls("body calls removed", nil)
	r.write(t, "G.scala", src)
	r.update(t, "G.scala")
	calls("restored", bodyOnly)
}

// A Lua local function or a Scala local def is not addressable from another
// file, so it is never a cross-language link end, even when a TypeScript file
// imports its file and exports a function of the same name.
func TestLocalFunctionsAreNeverCrossLanguageTargets(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Caller.scala": "object Caller {\n  def run(): Int = {\n    def helper(): Int = 1\n    helper()\n  }\n}\n",
		"m.lua":        "local function helper() end\nhelper()\n",
		"scala.ts":     "import { helper } from \"./Caller.scala\";\nexport function helper() {}\n",
		"lua.ts":       "import { helper } from \"./m.lua\";\nexport function helper() {}\n",
		// Control: a Rust module named local is an ordinary link target even
		// though its keys contain ":local:".
		"src/local.rs": "pub fn shared() {}\n",
		"rs.ts":        "import { shared } from \"./src/local.rs\";\nexport function shared() {}\n",
	})
	intoLocals := func(step string) {
		t.Helper()
		var control int
		if err := r.raw(t).QueryRowContext(r.ctx, `SELECT COUNT(*) FROM edges e JOIN symbols s ON s.id = e.dst_symbol_id JOIN files f ON f.id = s.file_id WHERE e.repo_id = ? AND e.edge_kind = ? AND f.path = 'src/local.rs' AND s.name = 'shared'`,
			r.repoID, store.EdgeKindCrossLanguageRef).Scan(&control); err != nil {
			t.Fatal(err)
		}
		if control == 0 {
			t.Fatalf("%s: the Rust crate::local function is no longer a cross-language target", step)
		}
		var n int
		if err := r.raw(t).QueryRowContext(r.ctx, `SELECT COUNT(*) FROM edges e JOIN symbols s ON s.id = e.dst_symbol_id WHERE e.repo_id = ? AND e.edge_kind = ? AND (s.stable_key GLOB 'func:lua:local:*' OR s.stable_key GLOB 'func:scala:local:*')`,
			r.repoID, store.EdgeKindCrossLanguageRef).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s: %d cross-language edges into local functions", step, n)
		}
		r.assertFreshParity(t, step)
	}
	intoLocals("fresh")
	r.write(t, "scala.ts", "import { helper } from \"./Caller.scala\";\nexport function helper() { return 1; }\n")
	r.update(t, "scala.ts")
	intoLocals("updated")
}

// A Dart local function is keyed func:dart:local:..., so it is never a
// cross-language link end either, even when a TypeScript file imports its
// file and exports a function of the same name.
func TestDartLocalFunctionIsNeverCrossLanguageTarget(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"lib/m.dart": "void outer() {\n  void helper() {}\n  helper();\n}\n",
		"dart.ts":    "import { helper } from \"./lib/m.dart\";\nexport function helper() {}\n",
	})
	check := func(step string) {
		t.Helper()
		var locals, into int
		if err := r.raw(t).QueryRowContext(r.ctx, `SELECT COUNT(*) FROM symbols WHERE repo_id = ? AND stable_key GLOB 'func:dart:local:helper:*'`, r.repoID).Scan(&locals); err != nil {
			t.Fatal(err)
		}
		if locals != 1 {
			t.Fatalf("%s: %d Dart local helper symbols, want 1", step, locals)
		}
		if err := r.raw(t).QueryRowContext(r.ctx, `SELECT COUNT(*) FROM edges e JOIN symbols s ON s.id = e.dst_symbol_id WHERE e.repo_id = ? AND e.edge_kind = ? AND s.stable_key GLOB 'func:*:local:*'`,
			r.repoID, store.EdgeKindCrossLanguageRef).Scan(&into); err != nil {
			t.Fatal(err)
		}
		if into != 0 {
			t.Fatalf("%s: %d cross-language edges into local functions", step, into)
		}
		// The bridge is live: the import still links, just not to the local.
		var bridged int
		if err := r.raw(t).QueryRowContext(r.ctx, `SELECT COUNT(*) FROM edges e JOIN symbols s ON s.id = e.dst_symbol_id WHERE e.repo_id = ? AND e.edge_kind = ? AND s.stable_key = 'func:dart:outer'`,
			r.repoID, store.EdgeKindCrossLanguageRef).Scan(&bridged); err != nil {
			t.Fatal(err)
		}
		if bridged == 0 {
			t.Fatalf("%s: no cross-language edge reached the Dart file", step)
		}
		r.assertFreshParity(t, step)
	}
	check("fresh")
	r.write(t, "dart.ts", "import { helper } from \"./lib/m.dart\";\nexport function helper() { return 1; }\n")
	r.update(t, "dart.ts")
	check("updated")
}

func TestLuaGlobalCallRemainsUnresolvedAndLifecycleParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"caller.lua":   `function caller() target() end`,
		"provider.lua": `function target() end`,
	})
	if got := r.edgeState(t, "caller.lua", "target"); got != "<no edge>" {
		t.Fatalf("unproven Lua global call resolved = %s", got)
	}
	r.assertFreshParity(t, "fresh")
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	r.write(t, "provider.lua", `function renamedTarget() end`)
	r.update(t, "provider.lua")
	if got := r.edgeState(t, "caller.lua", "target"); got != "<no edge>" {
		t.Fatalf("renamed global call gained an edge = %s", got)
	}
	r.assertFreshParity(t, "provider renamed")
	r.remove(t, "provider.lua")
	r.update(t, "provider.lua")
	r.assertFreshParity(t, "provider deleted")
}

// A bare call bound by lexical scope to a local function of the same file is
// resolved on every path; any other call in the same file stays unresolved, and
// a same-named global elsewhere never answers it.
func TestLuaLocalFunctionCallLifecycleParity(t *testing.T) {
	const caller = `local function helper() end
local function run() helper() missing() end
`
	r := newLifecycleRepo(t, tree{
		"caller.lua": caller,
		"other.lua":  "function helper() end\nfunction missing() end\n",
	})
	assertState := func(step, wantHelper string) {
		t.Helper()
		if got := r.edgeState(t, "caller.lua", "helper"); got != wantHelper {
			t.Fatalf("%s: helper edge = %q, want %q", step, got, wantHelper)
		}
		if got := r.edgeState(t, "caller.lua", "missing"); got != "<no edge>" {
			t.Fatalf("%s: unproven call gained an edge = %s", step, got)
		}
		if got := r.refTarget(t, "caller.lua", "missing"); got != "" {
			t.Fatalf("%s: unproven reference bound to %q", step, got)
		}
		r.assertFreshParity(t, step)
	}
	bound := ` => caller.lua:helper(function) [lua_local_function/high]`
	assertState("fresh", bound)
	if got := r.refTarget(t, "caller.lua", "helper"); got != "helper" {
		t.Fatalf("fresh: helper reference bound to %q", got)
	}
	if noop := r.update(t); noop.FilesChanged != 0 || noop.FilesIndexed != 0 {
		t.Fatalf("no-op update = %+v", noop)
	}
	assertState("no-op", bound)

	// Unrelated edits elsewhere neither steal nor drop the binding.
	r.write(t, "other.lua", "function helper() end\nfunction helper2() end\n")
	r.update(t, "other.lua")
	assertState("other edited", bound)

	// Renaming the declaration leaves the call with nothing to bind to.
	r.write(t, "caller.lua", strings.Replace(caller, "local function helper()", "local function renamed()", 1))
	r.update(t, "caller.lua")
	assertState("declaration renamed", "<no edge>")

	r.write(t, "caller.lua", caller)
	r.update(t, "caller.lua")
	assertState("declaration restored", bound)

	// Reassignment anywhere in scope withdraws the proof.
	r.write(t, "caller.lua", caller+"helper = nil\n")
	r.update(t, "caller.lua")
	assertState("reassigned", "<no edge>")

	r.remove(t, "other.lua")
	r.update(t, "other.lua")
	r.write(t, "caller.lua", caller)
	r.update(t, "caller.lua")
	assertState("other deleted", bound)
	r.remove(t, "caller.lua")
	r.update(t, "caller.lua")
	r.assertFreshParity(t, "caller deleted")
}

func TestCrossLanguageLinksFollowIncrementalLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src.ts":    "import { RenderReport } from \"./target.py\";\nexport function RenderReport() {}\n",
		"target.py": "def RenderReport():\n    pass\n",
	})
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("fresh index cross-language edges = %d, want 1", got)
	}

	r.write(t, "src.ts", "import { RenderReport } from \"./target.py\";\nexport function RenderReport() { return 1; }\n")
	r.update(t, "src.ts")
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("source replacement cross-language edges = %d, want 1", got)
	}

	r.write(t, "target.py", "def RenderReport():\n    return 1\n")
	r.update(t, "target.py")
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("destination replacement cross-language edges = %d, want 1", got)
	}

	r.write(t, "src.ts", "export function RenderReport() {}\n")
	r.update(t, "src.ts")
	if got := crossLanguageEdgeCount(t, r); got != 0 {
		t.Fatalf("import removal cross-language edges = %d, want 0", got)
	}

	r.write(t, "src.ts", "import { RenderReport } from \"./target.py\";\nexport function RenderReport() {}\n")
	r.update(t, "src.ts")
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("import addition cross-language edges = %d, want 1", got)
	}
}

func TestCrossLanguageLinksRetireActiveFileCandidate(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src.ts":    "import { RenderReport } from \"./target\";\nexport function RenderReport() {}\n",
		"target.py": "def RenderReport():\n    pass\n",
	})
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("initial cross-language edges = %d, want 1", got)
	}
	writeRepoConfig(t, r.root, 1, "")
	r.write(t, "target.ts", "export function Other() {}\n")
	current, err := r.store.CrossLanguageLinksCurrent(r.ctx, r.repoID)
	if err != nil || !current {
		t.Fatalf("marker before retirement = %v, %v; want current", current, err)
	}
	r.update(t, "target.ts")
	if got := crossLanguageEdgeCount(t, r); got != 0 {
		t.Fatalf("oversize active candidate left %d cross-language edges, want 0", got)
	}
	current, err = r.store.CrossLanguageLinksCurrent(r.ctx, r.repoID)
	if err != nil || !current {
		t.Fatalf("marker after retirement = %v, %v; want current", current, err)
	}
	r.write(t, "target.ts", "export function Other() {}\nmore metadata\n")
	r.update(t, "target.ts")
	current, err = r.store.CrossLanguageLinksCurrent(r.ctx, r.repoID)
	if err != nil || !current {
		t.Fatalf("marker after repeated retirement = %v, %v; want current", current, err)
	}
	r.remove(t, "target.ts")
	r.update(t, "target.ts")
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("removing retired candidate restored %d cross-language edges, want 1", got)
	}
}

func TestCrossLanguageLinksFailureRetriesOnUnchangedUpdate(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src.ts":    "import { RenderReport } from \"./target.py\";\nexport function RenderReport() {}\n",
		"target.py": "def RenderReport():\n    pass\n",
	})
	installCrossLanguageInsertFailure(t, r)
	r.write(t, "src.ts", "import { RenderReport } from \"./target.py\";\nexport function RenderReport() { return 1; }\n")
	if _, err := r.idx.Update(r.ctx, Options{RepoRoot: r.root, ScanKind: "update"}); err == nil {
		t.Fatal("update succeeded with injected cross-language failure")
	}
	if current, err := r.store.CrossLanguageLinksCurrent(r.ctx, r.repoID); err != nil || current {
		t.Fatalf("marker after failed reconciliation = %v, %v; want absent", current, err)
	}
	dropCrossLanguageInsertFailure(t, r)
	r.update(t)
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("retry cross-language edges = %d, want 1", got)
	}
	installCrossLanguageInsertFailure(t, r)
	if summary := r.update(t); summary.ResolveMode != "none" {
		t.Fatalf("third unchanged update ResolveMode = %q, want none", summary.ResolveMode)
	}
	dropCrossLanguageInsertFailure(t, r)
}

func TestCrossLanguageLinksUnchangedUpgradeRebuildsOnce(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src.ts":    "import { RenderReport } from \"./target.py\";\nexport function RenderReport() {}\n",
		"target.py": "def RenderReport():\n    pass\n",
	})
	raw, err := sql.Open(store.SQLiteDriverName(), r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(r.ctx, `DELETE FROM settings WHERE key = ?`, "derived.cross_language_links_current.v2."+strconv.FormatInt(r.repoID, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(r.ctx, `DELETE FROM edges WHERE repo_id = ? AND edge_kind = 'cross_language_ref'`, r.repoID); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	r.update(t)
	if got := crossLanguageEdgeCount(t, r); got != 1 {
		t.Fatalf("upgrade rebuild cross-language edges = %d, want 1", got)
	}
	installCrossLanguageInsertFailure(t, r)
	if summary := r.update(t); summary.ResolveMode != "none" {
		t.Fatalf("second unchanged upgrade update ResolveMode = %q, want none", summary.ResolveMode)
	}
	dropCrossLanguageInsertFailure(t, r)
}

func installCrossLanguageInsertFailure(t *testing.T, r *lifecycleRepo) {
	t.Helper()
	raw, err := sql.Open(store.SQLiteDriverName(), r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.ExecContext(r.ctx, `CREATE TRIGGER fail_cross_language_insert BEFORE INSERT ON edges
		WHEN NEW.edge_kind = 'cross_language_ref'
		BEGIN SELECT RAISE(ABORT, 'injected cross-language failure'); END`); err != nil {
		t.Fatal(err)
	}
}

func dropCrossLanguageInsertFailure(t *testing.T, r *lifecycleRepo) {
	t.Helper()
	raw, err := sql.Open(store.SQLiteDriverName(), r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.ExecContext(r.ctx, `DROP TRIGGER fail_cross_language_insert`); err != nil {
		t.Fatal(err)
	}
}

func writeRepoConfig(t *testing.T, root string, maxFileSize int64, parseErrorPolicy string) {
	t.Helper()
	dir := filepath.Join(root, ".codegraph")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"max_file_size_bytes": %d, "parse_error_policy": %q}`, maxFileSize, parseErrorPolicy)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func crossLanguageEdgeCount(t *testing.T, r *lifecycleRepo) int {
	t.Helper()
	edges, err := r.store.ExportEdgesPage(r.ctx, r.repoID, 10000, 0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, edge := range edges {
		if edge.Kind == store.EdgeKindCrossLanguageRef {
			count++
		}
	}
	return count
}

func TestTypeScriptModuleAcceptanceLifecycle(t *testing.T) {
	base := tree{
		"a.ts": "export function foo() {}\n",
		"b.ts": "function run() { foo(); }\n",
	}
	r := newLifecycleRepo(t, base)
	if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
		t.Fatalf("unimported call bound: %s", got)
	}
	r.write(t, "b.ts", "import { foo } from \"./a\";\nfunction run() { foo(); }\n")
	r.update(t, "b.ts")
	if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, "a.ts:a.foo") {
		t.Fatalf("named import: %s", got)
	}
	r.assertFreshParity(t, "named import added")
	r.write(t, "b.ts", "function run() { foo(); }\n")
	r.update(t, "b.ts")
	if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
		t.Fatalf("removed import remained bound: %s", got)
	}
	r.assertFreshParity(t, "named import removed")
}

func TestMixedScopedLanguagesDoNotCrossBind(t *testing.T) {
	files := tree{
		"rust/lib.rs":        "mod helper; fn run() { crate::helper::run(); }\n",
		"rust/helper.rs":     "pub fn run() {}\n",
		"java/a/Foo.java":    "package a; public class Foo { public static void run() {} }\n",
		"java/b/Call.java":   "package b; import a.Foo; class Call { void run() { Foo.run(); } }\n",
		"kotlin/a.kt":        "package a\nfun helper() {}\n",
		"kotlin/b.kt":        "package b\nimport a.helper\nfun run() { helper() }\n",
		"ts/a.ts":            "export function helper() {}\n",
		"ts/b.ts":            "import { helper } from \"./a\"\nfunction run() { helper() }\n",
		"lua/caller.lua":     "local function helper() end\nlocal function run() helper() end\nreturn {run = run}\n",
		"lua/util.lua":       "local M = {}\nfunction M.helper() end\nreturn M\n",
		"scala/Caller.scala": "package app\nobject Caller { def run(): Int = { def helper(): Int = 1; helper() } }\n",
		"dart/caller.dart":   "void helper() {}\nvoid main() { helper(); }\n",
	}
	r := newLifecycleRepo(t, files)
	other := newLifecycleRepo(t, files)
	wantOther := other.projection(t)
	checks := []struct {
		path, name, target string
	}{
		{"rust/lib.rs", "crate::helper::run", "rust/helper.rs"},
		{"java/b/Call.java", "Foo.run", "java/a/Foo.java"},
		{"kotlin/b.kt", "helper", "kotlin/a.kt"},
		{"ts/b.ts", "helper", "ts/a.ts"},
	}
	for _, check := range checks {
		if got := r.edgeState(t, check.path, check.name); !strings.Contains(got, check.target) {
			t.Fatalf("%s %s cross-language resolution = %s", check.path, check.name, got)
		}
	}
	r.write(t, "kotlin/a.kt", "package z\nfun helper() {}\n")
	r.update(t, "kotlin/a.kt")
	if got := other.projection(t); !equalStrings(got, wantOther) {
		t.Fatalf("second repository changed after first repository update: got %v want %v", got, wantOther)
	}
	r.assertFreshParity(t, "mixed scoped languages")

	// The Lua debug hazard withdraws Lua edges repository-wide and nothing
	// else: the Scala and Dart lexical edges stay bound through it.
	luaBound := ` => lua/caller.lua:helper(function) [lua_local_function/high]`
	scalaBound := ` => scala/Caller.scala:app.Caller.run.helper(function) [scala_local_function/high]`
	dartBound := ` => dart/caller.dart:helper(function) [dart_lexical_function/high]`
	assertLexical := func(step, wantLua string) {
		t.Helper()
		for _, c := range []struct{ path, want string }{
			{"lua/caller.lua", wantLua},
			{"scala/Caller.scala", scalaBound},
			{"dart/caller.dart", dartBound},
		} {
			got := r.edgeState(t, c.path, "helper")
			if got != c.want {
				t.Fatalf("%s: %s helper edge = %q, want %q", step, c.path, got, c.want)
			}
		}
		r.assertFreshParity(t, step)
	}
	assertLexical("lexical edges bound", luaBound)

	r.write(t, "lua/util.lua", "local M = {}\nfunction M.helper() end\ndebug.sethook(function() end, \"c\")\nreturn M\n")
	r.update(t, "lua/util.lua")
	assertLexical("lua debug hazard added", ` => :: [/]`)

	r.write(t, "lua/util.lua", files["lua/util.lua"])
	r.update(t, "lua/util.lua")
	assertLexical("lua debug hazard removed", luaBound)
}

func TestTypeScriptNamespaceAndReExportParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a.ts": "export function foo() {}\n",
		"b.ts": "export { foo as bar } from \"./a\";\n",
		"c.ts": "import { bar } from \"./b\";\nfunction run() { bar(); }\n",
	})
	if got := r.edgeState(t, "c.ts", "bar"); !strings.Contains(got, "a.ts:a.foo") {
		t.Fatalf("aliased re-export: %s", got)
	}
	r.assertFreshParity(t, "aliased re-export")
	r.write(t, "c.ts", "import * as ns from \"./a\";\nfunction run() { ns.foo(); }\n")
	r.update(t, "c.ts")
	if got := r.edgeState(t, "c.ts", "ns.foo"); !strings.Contains(got, "a.ts:a.foo") {
		t.Fatalf("namespace import: %s", got)
	}
	r.assertFreshParity(t, "namespace import")
}

func TestTypeScriptModuleQuerySurface(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a.ts": "export function foo() {}\n",
		"b.ts": "import { foo as bar } from \"./a\";\nfunction run() { bar(); }\n",
	})
	result, err := query.New(r.store, nil).FindCalleesResult(r.ctx, r.repoID, "b.run", 0, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Callees) != 1 || result.Callees[0].QualifiedName != "a.foo" || filepath.ToSlash(result.Callees[0].FilePath) != "a.ts" {
		t.Fatalf("TypeScript query result = %+v", result.Callees)
	}
}

func TestTypeScriptModuleCandidateLifecycle(t *testing.T) {
	t.Run("target addition and deletion", func(t *testing.T) {
		r := newLifecycleRepo(t, tree{"b.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"})
		if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
			t.Fatalf("initial = %s", got)
		}
		r.write(t, "a.ts", "export function foo() {}\n")
		r.update(t, "a.ts")
		if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, "a.ts:a.foo") {
			t.Fatalf("addition = %s", got)
		}
		r.assertFreshParity(t, "target addition")
		r.remove(t, "a.ts")
		r.update(t, "a.ts")
		if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
			t.Fatalf("deletion = %s", got)
		}
		r.assertFreshParity(t, "target deletion")
	})
	t.Run("ambiguity transitions", func(t *testing.T) {
		r := newLifecycleRepo(t, tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"})
		if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, "a.ts:a.foo") {
			t.Fatalf("unique = %s", got)
		}
		r.write(t, "a.tsx", "export function foo() {}\n")
		r.update(t, "a.tsx")
		if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
			t.Fatalf("competitor addition = %s", got)
		}
		r.assertFreshParity(t, "ambiguity addition")
		r.remove(t, "a.tsx")
		r.update(t, "a.tsx")
		if got := r.edgeState(t, "b.ts", "foo"); !strings.Contains(got, "a.ts:a.foo") {
			t.Fatalf("competitor deletion = %s", got)
		}
		r.assertFreshParity(t, "ambiguity deletion")
	})
	t.Run("target and caller moves", func(t *testing.T) {
		r := newLifecycleRepo(t, tree{"a.ts": "export function foo() {}\n", "sub/b.ts": "import { foo } from \"../a\";\nfunction run() { foo(); }\n"})
		r.remove(t, "a.ts")
		r.write(t, "c.ts", "export function foo() {}\n")
		r.write(t, "sub/b.ts", "import { foo } from \"../c\";\nfunction run() { foo(); }\n")
		r.update(t)
		if got := r.edgeState(t, "sub/b.ts", "foo"); !strings.Contains(got, "c.ts:c.foo") {
			t.Fatalf("target move = %s", got)
		}
		r.remove(t, "sub/b.ts")
		r.write(t, "deep/b.ts", "import { foo } from \"../c\";\nfunction run() { foo(); }\n")
		r.update(t)
		if got := r.edgeState(t, "deep/b.ts", "foo"); !strings.Contains(got, "c.ts:c.foo") {
			t.Fatalf("caller move = %s", got)
		}
		r.assertFreshParity(t, "caller move")
	})
}

func TestTypeScriptModuleQueryAcceptance(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a.ts": "export function foo() {}\nexport function bar() {}\n",
		"b.ts": "export * from \"./a\";\n",
		"c.ts": "import { foo as alias } from \"./b\";\nimport * as ns from \"./a\";\nfunction run() { alias(); ns.bar(); obj.foo(); }\n",
	})
	q := query.New(r.store, nil)
	got, err := q.FindCalleesResult(r.ctx, r.repoID, "c.run", 0, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Callees) != 2 {
		t.Fatalf("query callees = %+v, want named+namespace only", got.Callees)
	}
	for _, callee := range got.Callees {
		if (callee.QualifiedName != "a.foo" && callee.QualifiedName != "a.bar") || filepath.ToSlash(callee.FilePath) != "a.ts" {
			t.Fatalf("query target = %+v", callee)
		}
	}
	r.write(t, "b.ts", "")
	r.update(t, "b.ts")
	got, err = q.FindCalleesResult(r.ctx, r.repoID, "c.run", 0, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Callees) != 1 || got.Callees[0].QualifiedName != "a.bar" {
		t.Fatalf("query after re-export removal = %+v", got.Callees)
	}
}

func TestTypeScriptModuleIsolationAcceptance(t *testing.T) {
	base := tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"}
	a := newLifecycleRepo(t, base)
	b := newLifecycleRepo(t, base)
	before := b.projection(t)
	a.write(t, "a.ts", "export function bar() {}\n")
	a.update(t, "a.ts")
	if got := a.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
		t.Fatalf("repo A stale target = %s", got)
	}
	if got := b.projection(t); !reflect.DeepEqual(got, before) {
		t.Fatalf("repo B changed: before=%v after=%v", before, got)
	}
	a.assertFreshParity(t, "repo A isolation")

	a.write(t, "unrelated/a.ts", "export function foo() {}\n")
	a.write(t, "unrelated/b.ts", "function run() { foo(); }\n")
	a.update(t)
	if got := a.edgeState(t, "b.ts", "foo"); !strings.Contains(got, ":: [/") {
		t.Fatalf("unrelated export rescued import = %s", got)
	}
	if got := a.edgeState(t, "unrelated/b.ts", "foo"); !strings.Contains(got, ":: [/") {
		t.Fatalf("unrelated unimported call bound = %s", got)
	}
}

func TestTypeScriptDefaultImportLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a.ts": "export default function foo() {}\n",
		"b.ts": "import x from \"./a\";\nfunction run() { x(); }\n",
	})
	if got := r.edgeState(t, "b.ts", "x"); !strings.Contains(got, "a.ts:a.foo") {
		t.Fatalf("default import = %s", got)
	}
	r.write(t, "a.ts", "function foo() {}\n")
	r.update(t, "a.ts")
	if got := r.edgeState(t, "b.ts", "x"); !strings.Contains(got, ":: [/") {
		t.Fatalf("removed default export = %s", got)
	}
	r.assertFreshParity(t, "default export removal")
}

func TestTypeScriptModuleAcceptanceMatrix(t *testing.T) {
	tests := []struct {
		name, dst, want string
		base            tree
		mutate          func(*lifecycleRepo, *testing.T)
	}{
		{"A same-file", "foo", "b.ts:b.foo", tree{"b.ts": "function foo() {}\nfunction run() { foo(); }\n"}, func(*lifecycleRepo, *testing.T) {}},
		{"B import added", "foo", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "function run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "import { foo } from \"./a\";\nfunction run() { foo(); }\n")
			r.update(t, "b.ts")
		}},
		{"C import removed", "foo", ":: [", tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "function run() { foo(); }\n")
			r.update(t, "b.ts")
		}},
		{"D alias changed", "baz", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo as bar } from \"./a\";\nfunction run() { bar(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "import { foo as baz } from \"./a\";\nfunction run() { baz(); }\n")
			r.update(t, "b.ts")
		}},
		{"E stale alias", "bar", ":: [", tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo as bar } from \"./a\";\nfunction run() { bar(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "import { foo as baz } from \"./a\";\nfunction run() { bar(); }\n")
			r.update(t, "b.ts")
		}},
		{"F namespace", "mod.foo", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "import * as ns from \"./a\";\nfunction run() { ns.foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "import * as mod from \"./a\";\nfunction run() { mod.foo(); }\n")
			r.update(t, "b.ts")
		}},
		{"G module path", "foo", "c.ts:c.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.remove(t, "a.ts")
			r.write(t, "c.ts", "export function foo() {}\n")
			r.write(t, "b.ts", "import { foo } from \"./c\";\nfunction run() { foo(); }\n")
			r.update(t)
		}},
		{"H named re-export", "foo", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "", "c.ts": "import { foo } from \"./b\";\nfunction run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "export { foo } from \"./a\";\n")
			r.update(t, "b.ts")
		}},
		{"I aliased re-export", "baz", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "export { foo as baz } from \"./a\";\n", "c.ts": "import { baz } from \"./b\";\nfunction run() { baz(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.ts", "export { foo as baz } from \"./a\";\n")
			r.update(t, "b.ts")
		}},
		{"J star competitor added", "foo", ":: [", tree{"a.ts": "export function foo() {}\n", "b.ts": "export function foo() {}\n", "barrel.ts": "export * from \"./a\";\n", "c.ts": "import { foo } from \"./barrel\";\nfunction run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "barrel.ts", "export * from \"./a\";\nexport * from \"./b\";\n")
			r.update(t, "barrel.ts")
		}},
		{"K star competitor removed", "foo", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "export function foo() {}\n", "barrel.ts": "export * from \"./a\";\nexport * from \"./b\";\n", "c.ts": "import { foo } from \"./barrel\";\nfunction run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "barrel.ts", "export * from \"./a\";\n")
			r.update(t, "barrel.ts")
		}},
		{"L target delete", "foo", ":: [", tree{"a.ts": "export function foo() {}\n", "b.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"}, func(r *lifecycleRepo, t *testing.T) { r.remove(t, "a.ts"); r.update(t) }},
		{"M cycle", "foo", ":: [", tree{"a.ts": "export { foo } from \"./b\";\n", "b.ts": "export { foo } from \"./a\";\n", "c.ts": "import { foo } from \"./a\";\nfunction run() { foo(); }\n"}, func(*lifecycleRepo, *testing.T) {}},
		{"N explicit over star", "foo", "a.ts:a.foo", tree{"a.ts": "export function foo() {}\n", "b.ts": "export function foo() {}\n", "barrel.ts": "export { foo } from \"./a\"; export * from \"./b\";\n", "c.ts": "import { foo } from \"./barrel\";\nfunction run() { foo(); }\n"}, func(*lifecycleRepo, *testing.T) {}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tc.base)
			tc.mutate(r, t)
			r.assertFreshParity(t, tc.name)
			got := r.edgeState(t, "c.ts", tc.dst)
			if got == "<no edge>" {
				got = r.edgeState(t, "b.ts", tc.dst)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("want %q, got %s; projection=%v", tc.want, got, r.projection(t))
			}
		})
	}
}

func TestKotlinPackageScopeProductSemantics(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a/Helper.kt": `package a
fun helper() {}`,
		"b/Helper.kt": `package b
fun helper() {}`,
		"a/Caller.kt": `package a
fun run() { helper() }`,
		"c/Caller.kt": `package c
fun run() { helper() }`,
	})
	if got := r.edgeState(t, "a/Caller.kt", "helper"); !strings.Contains(got, "a/Helper.kt:a.helper") {
		t.Fatalf("same-package Kotlin call = %s", got)
	}
	if got := r.edgeState(t, "c/Caller.kt", "helper"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("foreign-package Kotlin call = %s", got)
	}
}

func TestKotlinPackageScopeAcceptanceMatrix(t *testing.T) {
	cases := []struct {
		name   string
		dst    string
		base   tree
		mutate func(*lifecycleRepo, *testing.T)
		want   string
	}{
		{"A same-package", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package a\nfun run() { helper() }"}, func(*lifecycleRepo, *testing.T) {}, "a.kt"},
		{"B import added", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.kt", "package b\nimport a.helper\nfun run() { helper() }")
			r.update(t, "caller.kt")
		}, "a.kt"},
		{"C import removed", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.kt", "package b\nfun run() { helper() }")
			r.update(t, "caller.kt")
		}, ":: [/]"},
		{"D alias changed", "new", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper as old\nfun run() { old() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.kt", "package b\nimport a.helper as new\nfun run() { new() }")
			r.update(t, "caller.kt")
		}, "a.kt"},
		{"E stale alias", "old", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper as old\nfun run() { old() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.kt", "package b\nimport a.helper as new\nfun run() { old() }")
			r.update(t, "caller.kt")
		}, ":: [/]"},
		{"F wildcard competitor", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package c\nimport a.*\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.kt", "package b\nfun helper() {}")
			r.write(t, "caller.kt", "package c\nimport a.*\nimport b.*\nfun run() { helper() }")
			r.update(t, "b.kt", "caller.kt")
		}, ":: [/]"},
		{"G wildcard competitor removed", "helper", tree{"a.kt": "package a\nfun helper() {}", "b.kt": "package b\nfun helper() {}", "caller.kt": "package c\nimport a.*\nimport b.*\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.kt", "package c\nimport a.*\nfun run() { helper() }")
			r.update(t, "caller.kt")
		}, "a.kt"},
		{"H package changed", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a.kt", "package z\nfun helper() {}")
			r.update(t, "a.kt")
		}, ":: [/]"},
		{"I target renamed", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a.kt", "package a\nfun renamed() {}")
			r.update(t, "a.kt")
		}, ":: [/]"},
		{"J target deleted", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) { r.remove(t, "a.kt"); r.update(t) }, ":: [/]"},
		{"K object member", "Util.run", tree{"util.kt": "package a\nobject Util { fun run() {} }", "caller.kt": "package b\nimport a.Util\nfun call() { Util.run() }"}, func(*lifecycleRepo, *testing.T) {}, "util.kt"},
		{"L owner moved", "Util.run", tree{"util.kt": "package a\nobject Util { fun run() {} }", "caller.kt": "package b\nimport a.Util\nfun call() { Util.run() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "util.kt", "package z\nobject Util { fun run() {} }")
			r.update(t, "util.kt")
		}, ":: [/]"},
		{"M visibility changed", "helper", tree{"a.kt": "package a\nfun helper() {}", "caller.kt": "package b\nimport a.helper\nfun run() { helper() }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a.kt", "package a\nprivate fun helper() {}")
			r.update(t, "a.kt")
		}, ":: [/]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tc.base)
			tc.mutate(r, t)
			r.assertFreshParity(t, tc.name)
			if got := r.edgeState(t, "caller.kt", tc.dst); !strings.Contains(got, tc.want) {
				t.Fatalf("want %q, got %s; projection=%v", tc.want, got, r.projection(t))
			}
		})
	}
}

func TestKotlinPackageScopeQuerySurface(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a.kt":      "package a\nfun helper() {}",
		"caller.kt": "package b\nimport a.helper as h\nfun run() { h() }",
	})
	result, err := query.New(r.store, nil).FindCalleesResult(r.ctx, r.repoID, "b.run", 0, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Callees) != 1 || result.Callees[0].QualifiedName != "a.helper" {
		t.Fatalf("query alias result = %+v", result)
	}
	if got := r.edgeState(t, "caller.kt", "h"); !strings.Contains(got, "a.kt:a.helper(function) [kotlin_import_scope/high]") {
		t.Fatalf("alias provenance = %s", got)
	}

	r = newLifecycleRepo(t, tree{
		"a.kt":      "package a\nfun helper() {}",
		"b.kt":      "package b\nfun helper() {}",
		"caller.kt": "package c\nimport a.*\nimport b.*\nfun run() { helper() }",
	})
	result, err = query.New(r.store, nil).FindCalleesResult(r.ctx, r.repoID, "c.run", 0, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Callees) != 0 {
		t.Fatalf("ambiguous query result = %+v", result)
	}
}

func TestKotlinPackageScopeMultiRepoIsolation(t *testing.T) {
	files := tree{
		"a.kt":      "package a\nfun helper() {}",
		"caller.kt": "package b\nimport a.helper\nfun run() { helper() }",
	}
	a := newLifecycleRepo(t, files)
	b := newLifecycleRepo(t, files)
	wantB := b.projection(t)
	a.write(t, "a.kt", "package z\nfun helper() {}")
	summary := a.update(t, "a.kt")
	if summary.ResolveMode == "repo" {
		t.Fatalf("local Kotlin update used repo-wide resolution: %+v", summary)
	}
	if got := b.projection(t); !equalStrings(got, wantB) {
		t.Fatalf("repo B changed after repo A update: got %v want %v", got, wantB)
	}
}

func TestKotlinDefaultPackageIsNotGlobal(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"helper.kt":  "fun helper() {}",
		"default.kt": "fun run() { helper() }",
		"named.kt":   "package named\nfun run() { helper() }",
	})
	if got := r.edgeState(t, "default.kt", "helper"); !strings.Contains(got, "helper.kt:helper") {
		t.Fatalf("default-package binding = %s", got)
	}
	if got := r.edgeState(t, "named.kt", "helper"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("named package saw default package = %s", got)
	}
	r.assertFreshParity(t, "default package")
}

func TestRustModuleScopeResolvesOnlyDeclaredModule(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"lib.rs":   `mod a; fn run() { crate::a::helper(); }`,
		"a.rs":     `pub fn helper() {}`,
		"other.rs": `pub fn helper() {}`,
	})
	if got := r.edgeState(t, "lib.rs", "crate::a::helper"); !strings.Contains(got, "a.rs:crate::a::helper") {
		t.Fatalf("crate-qualified Rust call = %s", got)
	}
}

func TestRustModuleScopeReexportsAndVisibility(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"lib.rs": `mod source; mod barrel; mod sibling; fn run() {
			crate::barrel::public_helper();
			crate::source::private_helper();
			crate::sibling::private_helper();
		}`,
		"source.rs":  `pub fn public_helper() {} fn private_helper() {}`,
		"barrel.rs":  `pub use crate::source::public_helper as public_helper;`,
		"sibling.rs": `fn private_helper() {}`,
	})
	if got := r.edgeState(t, "lib.rs", "crate::barrel::public_helper"); !strings.Contains(got, "source.rs:crate::source::public_helper") {
		t.Fatalf("re-export = %s", got)
	}
	for _, name := range []string{"crate::source::private_helper", "crate::sibling::private_helper"} {
		if got := r.edgeState(t, "lib.rs", name); !strings.Contains(got, ":: [/]") {
			t.Fatalf("inaccessible %s = %s", name, got)
		}
	}
}

func TestRustModuleScopeProductSemantics(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src/lib.rs":     `mod source; mod b; mod c; mod s1; mod s2; mod barrel; mod cycle_a; mod cycle_b; fn run() { crate::c::public_helper(); crate::barrel::helper(); crate::cycle_a::x(); crate::ghost::helper(); }`,
		"src/source.rs":  `pub fn helper() {}`,
		"src/b.rs":       `pub use crate::source::helper as h;`,
		"src/c.rs":       `pub use crate::b::h as public_helper;`,
		"src/s1.rs":      `pub fn helper() {}`,
		"src/s2.rs":      `pub fn helper() {}`,
		"src/barrel.rs":  `pub use crate::s1::*; pub use crate::s2::*;`,
		"src/cycle_a.rs": `pub use crate::cycle_b::x;`,
		"src/cycle_b.rs": `pub use crate::cycle_a::x;`,
		"src/ghost.rs":   `pub fn helper() {}`,
		"alt/main.rs":    `mod util; fn run() { crate::util::run(); }`,
		"alt/util.rs":    `pub fn run() {}`,
	})
	if got := r.edgeState(t, "src/lib.rs", "crate::c::public_helper"); !strings.Contains(got, "source.rs:crate::source::helper") {
		t.Fatalf("multi-hop alias = %s", got)
	}
	for _, name := range []string{"crate::barrel::helper", "crate::cycle_a::x", "crate::ghost::helper"} {
		if got := r.edgeState(t, "src/lib.rs", name); !strings.Contains(got, ":: [/]") {
			t.Fatalf("Rust fail-closed %s = %s", name, got)
		}
	}
	if got := r.edgeState(t, "alt/main.rs", "crate::util::run"); !strings.Contains(got, "alt/util.rs:crate::util::run") {
		t.Fatalf("independent bin crate = %s", got)
	}
}

func TestRustModuleScopeKeepsCrateRootsIsolated(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src/lib.rs":  `mod util; fn run() { crate::util::helper(); }`,
		"src/util.rs": `pub fn helper() {}`,
		"alt/main.rs": `mod util; fn run() { crate::util::helper(); }`,
		"alt/util.rs": `pub fn helper() {}`,
	})
	if got := r.edgeState(t, "src/lib.rs", "crate::util::helper"); !strings.Contains(got, "src/util.rs") {
		t.Fatalf("src crate binding = %s", got)
	}
	if got := r.edgeState(t, "alt/main.rs", "crate::util::helper"); !strings.Contains(got, "alt/util.rs") {
		t.Fatalf("alt crate binding = %s", got)
	}
}

func TestRustModuleScopeAcceptanceMatrix(t *testing.T) {
	tests := []struct {
		name   string
		base   tree
		mutate func(*lifecycleRepo, *testing.T)
		check  func(*lifecycleRepo, *testing.T)
	}{
		{"A same-module unique", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "a.rs")
		}},
		{"B eligible competitor added", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::*; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b.rs", "pub fn helper() {}")
			r.write(t, "lib.rs", "mod a; mod b; mod caller;")
			r.update(t, "b.rs", "lib.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "a.rs")
		}},
		{"C competitor removed", tree{
			"lib.rs":    "mod a; mod b; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"b.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::*; use crate::b::*; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.remove(t, "b.rs")
			r.write(t, "lib.rs", "mod a; mod caller;")
			r.update(t)
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "a.rs")
		}},
		{"D explicit use added", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.rs", "use crate::a::helper; fn run() { helper(); }")
			r.update(t, "caller.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "a.rs")
		}},
		{"E explicit use removed", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.rs", "fn run() { helper(); }")
			r.update(t, "caller.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
		}},
		{"F alias changed", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper as old; fn run() { old(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.rs", "use crate::a::helper as new; fn run() { new(); }")
			r.update(t, "caller.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "new", "a.rs")
		}},
		{"F2 alias changed, stale call", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper as old; fn run() { old(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "caller.rs", "use crate::a::helper as new; fn run() { old(); }")
			r.update(t, "caller.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "old")
		}},
		{"G target renamed", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a.rs", "pub fn renamed() {}")
			r.update(t, "a.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
		}},
		{"H target deleted", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.remove(t, "a.rs")
			r.update(t)
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
		}},
		{"I mod declaration removed", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "lib.rs", "mod caller;")
			r.update(t, "lib.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
		}},
		{"J module moved", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.remove(t, "a.rs")
			r.write(t, "b.rs", "pub fn helper() {}")
			r.write(t, "lib.rs", "mod b; mod caller;")
			r.write(t, "caller.rs", "use crate::b::helper; fn run() { helper(); }")
			r.update(t)
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "b.rs")
		}},
		{"K visibility restricted", tree{
			"lib.rs":    "mod a; mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a.rs", "fn helper() {}")
			r.update(t, "a.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
		}},
		{"L pub-use add/remove", tree{
			"lib.rs":    "mod source; mod barrel; mod caller;",
			"source.rs": "pub fn helper() {}",
			"barrel.rs": "",
			"caller.rs": "use crate::barrel::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
			r.write(t, "barrel.rs", "pub use crate::source::helper;")
			r.update(t, "barrel.rs")
			assertRustResolved(t, r, "caller.rs", "helper", "source.rs")
			r.write(t, "barrel.rs", "")
			r.update(t, "barrel.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
		}},
		{"M mod declaration added", tree{
			"lib.rs":    "mod caller;",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::a::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "caller.rs", "helper")
			r.write(t, "lib.rs", "mod a; mod caller;")
			r.update(t, "lib.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "a.rs")
		}},
		{"N module renamed", tree{
			"lib.rs":    "mod helper; mod caller;",
			"helper.rs": "pub fn run() {}",
			"caller.rs": "use crate::helper::run; fn go() { run(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "run", "helper.rs")
			r.remove(t, "helper.rs")
			r.write(t, "util.rs", "pub fn run() {}")
			r.write(t, "lib.rs", "mod util; mod caller;")
			r.write(t, "caller.rs", "use crate::util::run; fn go() { run(); }")
			r.update(t)
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "run", "util.rs")
		}},
		// An inline module's items live in the file that declares it, so a
		// cross-file `use` of one resolves there (as rustc does), and the
		// sibling file module beside it must keep resolving.
		{"O inline module item from another file", tree{
			"lib.rs":    "mod caller; mod a; mod inner { pub fn helper() {} }",
			"a.rs":      "pub fn helper() {}",
			"caller.rs": "use crate::inner::helper; fn run() { helper(); }",
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "lib.rs")
			r.write(t, "caller.rs", "use crate::a::helper; fn run() { helper(); }")
			r.update(t, "caller.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustResolved(t, r, "caller.rs", "helper", "a.rs")
		}},
		{"P sibling crate untouched", tree{
			"src/lib.rs":  "mod util; fn run() { crate::util::helper(); }",
			"src/util.rs": "pub fn helper() {}",
			"alt/main.rs": "mod util; fn run() { crate::util::helper(); }",
			"alt/util.rs": "pub fn helper() {}",
		}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "src/lib.rs", "fn run() { crate::util::helper(); }")
			r.update(t, "src/lib.rs")
		}, func(r *lifecycleRepo, t *testing.T) {
			assertRustUnresolved(t, r, "src/lib.rs", "crate::util::helper")
			assertRustResolved(t, r, "alt/main.rs", "crate::util::helper", "alt/util.rs")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tc.base)
			tc.mutate(r, t)
			r.assertFreshParity(t, tc.name)
			tc.check(r, t)
		})
	}
}

func assertRustResolved(t *testing.T, r *lifecycleRepo, src, name, target string) {
	t.Helper()
	if got := r.edgeState(t, src, name); !strings.Contains(got, target) {
		t.Fatalf("%s %s: want target %q, got %s", src, name, target, got)
	}
}

func assertRustUnresolved(t *testing.T, r *lifecycleRepo, src, name string) {
	t.Helper()
	if got := r.edgeState(t, src, name); !strings.Contains(got, ":: [/") {
		t.Fatalf("%s %s: want unresolved, got %s", src, name, got)
	}
}

func newLifecycleRepo(t *testing.T, files tree) *lifecycleRepo {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "codegraph.sqlite")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	r := &lifecycleRepo{ctx: ctx, root: root, dbPath: dbPath, store: s, idx: New(s, lifecycleRegistry(), nil)}
	for rel, content := range files {
		r.write(t, rel, content)
	}
	if _, err := r.idx.Index(ctx, Options{RepoRoot: root, ScanKind: "index"}); err != nil {
		t.Fatalf("index: %v", err)
	}
	repo, err := s.UpsertRepo(ctx, root)
	if err != nil {
		t.Fatalf("upsert repo: %v", err)
	}
	r.repoID = repo.ID
	return r
}

func (r *lifecycleRepo) write(t *testing.T, rel, content string) {
	t.Helper()
	abs := filepath.Join(r.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func (r *lifecycleRepo) remove(t *testing.T, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(r.root, filepath.FromSlash(rel))); err != nil {
		t.Fatalf("remove %s: %v", rel, err)
	}
}

// update runs an ordinary incremental update. With no paths it is a whole-tree
// update scan (the `codegraph update` shape, deletions via MarkMissingDeleted);
// with paths it is the path-scoped shape (deletions via MarkFilesDeletedBatch).
func (r *lifecycleRepo) update(t *testing.T, paths ...string) store.ScanSummary {
	t.Helper()
	summary, err := r.idx.Update(r.ctx, Options{RepoRoot: r.root, ScanKind: "update", Paths: paths})
	if err != nil {
		t.Fatalf("update(%v): %v", paths, err)
	}
	return summary
}

// projection renders the repository's relationships as sorted, id-free text --
// the P22.8 semantic projection, rebuilt here on the exported export API
// because the store's own helper is package-private to its tests.
//
// Every field is a semantic identity (file path, qualified name, source line,
// strategy, confidence). No row ids and no timestamps, so two databases that
// hold the same graph render identically however they were built.
func (r *lifecycleRepo) projection(t *testing.T) []string {
	t.Helper()
	symbols, err := r.store.ExportSymbolsPage(r.ctx, r.repoID, 100000, 0)
	if err != nil {
		t.Fatalf("export symbols: %v", err)
	}
	symbolFile := make(map[int64]string, len(symbols))
	for _, sym := range symbols {
		symbolFile[sym.ID] = filepath.ToSlash(sym.FilePath)
	}
	edges, err := r.store.ExportEdgesPage(r.ctx, r.repoID, 100000, 0)
	if err != nil {
		t.Fatalf("export edges: %v", err)
	}
	lines := make([]string, 0, len(edges))
	for _, e := range edges {
		dst := "::"
		if e.DstSymbolID != nil {
			dst = symbolFile[*e.DstSymbolID] + ":" + e.DstQualifiedName + "(" + e.DstKind + ")"
		}
		lines = append(lines, "edge "+filepath.ToSlash(e.FilePath)+":"+e.SrcQualifiedName+
			" -"+e.Kind+`-> "`+e.DstName+`" => `+dst+
			" ["+e.ResolutionStrategy+"/"+e.ResolutionConfidence+"]")
	}
	sort.Strings(lines)
	return lines
}

// currentTree reads the repository back off disk, so a fresh index can be run
// over exactly what the incremental run ended up with.
func (r *lifecycleRepo) currentTree(t *testing.T) tree {
	t.Helper()
	files := tree{}
	err := filepath.WalkDir(r.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(r.root, path)
		if relErr != nil {
			return relErr
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		files[filepath.ToSlash(rel)] = string(content)
		return nil
	})
	if err != nil {
		t.Fatalf("read tree: %v", err)
	}
	return files
}

// freshProjection indexes the given tree from scratch in its own database.
func freshProjection(t *testing.T, files tree) []string {
	t.Helper()
	return newLifecycleRepo(t, files).projection(t)
}

// assertFreshParity is the whole point: the updated database must project
// exactly what a fresh index of the same final tree projects.
func (r *lifecycleRepo) assertFreshParity(t *testing.T, step string) {
	t.Helper()
	got := r.projection(t)
	want := freshProjection(t, r.currentTree(t))
	if diff := projectionDiff(want, got); diff != "" {
		t.Fatalf("%s: update diverges from a fresh index of the same tree:\n%s", step, diff)
	}
}

func projectionDiff(want, got []string) string {
	inWant := map[string]int{}
	for _, line := range want {
		inWant[line]++
	}
	var only []string
	for _, line := range got {
		if inWant[line] > 0 {
			inWant[line]--
			continue
		}
		only = append(only, "update-only: "+line)
	}
	for line, n := range inWant {
		for i := 0; i < n; i++ {
			only = append(only, "fresh-only:  "+line)
		}
	}
	sort.Strings(only)
	return strings.Join(only, "\n")
}

// edgeState renders one caller's outgoing edge for a dst_name, so a test can
// assert the decision itself rather than only parity.
func (r *lifecycleRepo) edgeState(t *testing.T, srcPath, dstName string) string {
	t.Helper()
	prefix := "edge " + srcPath + ":"
	for _, line := range r.projection(t) {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		for _, kind := range []string{"calls", "constructs"} {
			needle := `-` + kind + `-> "` + dstName + `"`
			if strings.Contains(line, needle) {
				return line[strings.Index(line, needle)+len(needle):]
			}
		}
	}
	return "<no edge>"
}

// -- removed declaration ------------------------------------------------------

const pyCaller = "from helpers_a import *\n\n\ndef run():\n    return Foo()\n"

func ambiguousPythonTree() tree {
	return tree{
		"helpers_a.py": "def Foo():\n    return 1\n",
		"helpers_b.py": "def Foo():\n    return 2\n",
		"main.py":      pyCaller,
	}
}

// The reproduction: two declarations make the bare call undecidable, removing
// one makes it decidable again, and an ordinary update must notice.
func TestUpdateReconsidersEdgeAfterCompetingDeclarationRemoved(t *testing.T) {
	r := newLifecycleRepo(t, ambiguousPythonTree())
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("initial state: want unresolved, got %s", got)
	}
	r.assertFreshParity(t, "initial")

	// helpers_b keeps existing; it just stops declaring Foo.
	r.write(t, "helpers_b.py", "def Bar():\n    return 2\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
		t.Fatalf("after removing the competing declaration: want a binding to helpers_a.Foo, got %s", got)
	}
	r.assertFreshParity(t, "after removal")
}

// Removal is not, by itself, evidence that the survivor wins: a third
// declaration keeps the name undecidable.
func TestUpdateKeepsEdgeUnresolvedWhenAnotherDeclarationRemains(t *testing.T) {
	files := ambiguousPythonTree()
	files["helpers_c.py"] = "def Foo():\n    return 3\n"
	r := newLifecycleRepo(t, files)

	r.write(t, "helpers_b.py", "def Bar():\n    return 2\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("two declarations still remain; want unresolved, got %s", got)
	}
	r.assertFreshParity(t, "after removal with a third declaration")
}

// Deleting the whole file must mean the same thing as deleting the declaration,
// on both update shapes: a path-scoped update (MarkFilesDeletedBatch) and a
// whole-tree update scan (MarkMissingDeleted).
func TestUpdateReconsidersEdgeAfterCompetingFileDeleted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"whole-tree update scan", nil},
		{"path-scoped update", []string{"helpers_b.py"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, ambiguousPythonTree())
			r.remove(t, "helpers_b.py")
			summary := r.update(t, tc.paths...)

			// The summary has to admit that edge resolution ran: a deletion-only
			// run used to report `test_links`, and a mode that denies the work
			// is how this class stayed invisible.
			if summary.ResolveMode != "paths+names" {
				t.Fatalf("ResolveMode = %q, want paths+names", summary.ResolveMode)
			}
			if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
				t.Fatalf("after deleting the competing file: want a binding to helpers_a.Foo, got %s", got)
			}
			r.assertFreshParity(t, "after file deletion")
		})
	}
}

// A rename removes one name and adds another in the same write. Both sides have
// to reach the invalidation/reconsideration pass.
func TestUpdateCarriesBothSidesOfARename(t *testing.T) {
	files := ambiguousPythonTree()
	// A second caller, for the name the rename introduces. It is unresolved to
	// begin with (nothing declares Bar) and must bind after the rename.
	files["other.py"] = "from helpers_b import *\n\n\ndef go():\n    return Bar()\n"
	r := newLifecycleRepo(t, files)
	if got := r.edgeState(t, "other.py", "Bar"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("initial Bar: want unresolved, got %s", got)
	}

	r.write(t, "helpers_b.py", "def Bar():\n    return 2\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
		t.Fatalf("rename removed the competing Foo; want a binding, got %s", got)
	}
	if got := r.edgeState(t, "other.py", "Bar"); !strings.Contains(got, "helpers_b.py") {
		t.Fatalf("rename added Bar; want a binding, got %s", got)
	}
	r.assertFreshParity(t, "after rename")
}

// The direction P22.8 fixed, kept as a direct regression: P22.12 must not fix
// removal by breaking addition.
func TestUpdateInvalidatesWhenCompetingDeclarationArrives(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"helpers_a.py": "def Foo():\n    return 1\n",
		"main.py":      pyCaller,
	})
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
		t.Fatalf("initial state: want a binding, got %s", got)
	}

	r.write(t, "helpers_b.py", "def Foo():\n    return 2\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("a second declaration arrived; want unresolved, got %s", got)
	}
	r.assertFreshParity(t, "after arrival")
}

// Resolved and unresolved must be able to alternate indefinitely, with no
// sticky state in either direction, entirely through incremental updates.
func TestAmbiguityOscillatesWithFreshParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"helpers_a.py": "def Foo():\n    return 1\n",
		"main.py":      pyCaller,
	})
	competing := "def Foo():\n    return 2\n"
	absent := "def Bar():\n    return 2\n"

	for round := 0; round < 3; round++ {
		if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
			t.Fatalf("round %d: one declaration, want a binding, got %s", round, got)
		}
		r.assertFreshParity(t, "one declaration")

		r.write(t, "helpers_b.py", competing)
		r.update(t)
		if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, ":: [/]") {
			t.Fatalf("round %d: two declarations, want unresolved, got %s", round, got)
		}
		r.assertFreshParity(t, "two declarations")

		r.write(t, "helpers_b.py", absent)
		r.update(t)
	}
}

// Deleting and recreating the destination itself, with a competitor appearing
// in between. Every step must match a fresh index of that exact tree.
func TestTargetDeleteAndRecreateLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"helpers_a.py": "def Foo():\n    return 1\n",
		"main.py":      pyCaller,
	})
	r.assertFreshParity(t, "initial")

	r.remove(t, "helpers_a.py")
	r.update(t)
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("destination deleted; want unresolved, got %s", got)
	}
	r.assertFreshParity(t, "destination deleted")

	r.write(t, "helpers_b.py", "def Foo():\n    return 2\n")
	r.update(t)
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_b.py") {
		t.Fatalf("a new sole declaration; want a binding to helpers_b.Foo, got %s", got)
	}
	r.assertFreshParity(t, "replacement declared")

	r.write(t, "helpers_a.py", "def Foo():\n    return 1\n")
	r.update(t)
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("both declarations back; want unresolved, got %s", got)
	}
	r.assertFreshParity(t, "both declared")

	r.remove(t, "helpers_b.py")
	r.update(t)
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
		t.Fatalf("one declaration left; want a binding to helpers_a.Foo, got %s", got)
	}
	r.assertFreshParity(t, "back to one")
}

// -- gates that removal must not weaken ---------------------------------------

// P22.6: a bare Go call is answered by its own package. Removing a package-local
// declaration must leave the edge unresolved, never hand it to an unrelated
// package's symbol of the same name.
func TestRemovedGoDeclarationDoesNotEscapePackageScope(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"go.mod":         "module example.com/proj\n",
		"pkga/a.go":      "package pkga\n\nfunc Foo() int { return 1 }\n",
		"pkga/dup.go":    "package pkga\n\nfunc Foo2() int { return Foo() }\n",
		"pkgb/b.go":      "package pkgb\n\nfunc Foo() int { return 2 }\n",
		"pkgb/caller.go": "package pkgb\n\nfunc Call() int { return Foo() }\n",
	})
	r.assertFreshParity(t, "initial")

	// pkgb stops declaring Foo. pkga's Foo is now the repository's only Foo, and
	// must still not be reachable from pkgb.
	r.write(t, "pkgb/b.go", "package pkgb\n\nfunc Bar() int { return 2 }\n")
	r.update(t)

	if got := r.edgeState(t, filepath.ToSlash(filepath.Join("pkgb", "caller.go")), "Foo"); strings.Contains(got, "pkga") {
		t.Fatalf("a removed package-local Foo let pkgb bind pkga's: %s", got)
	}
	r.assertFreshParity(t, "after package-local removal")
}

// P2/P22.7: an old name is a trigger key, not permission to widen candidate
// semantics. Removing a Python Foo must not wake a Go Foo for a Python caller.
func TestRemovedNameDoesNotCrossLanguages(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"go.mod":       "module example.com/proj\n",
		"pkga/a.go":    "package pkga\n\nfunc Foo() int { return 1 }\n",
		"helpers_a.py": "def Foo():\n    return 1\n",
		"helpers_b.py": "def Foo():\n    return 2\n",
		"main.py":      pyCaller,
	})
	r.write(t, "helpers_b.py", "def Bar():\n    return 2\n")
	r.update(t)

	got := r.edgeState(t, "main.py", "Foo")
	if strings.Contains(got, "pkga") {
		t.Fatalf("a Python call bound a Go symbol after a removal: %s", got)
	}
	r.assertFreshParity(t, "after cross-language removal")
}

// C++ receiver preservation: a receiver-qualified C++ spelling matches nothing
// at any evidence level, and a removal that makes a bare `size` unique must not
// change that.
func TestRemovedDeclarationDoesNotWakeCppReceiverCall(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a.cc":      "struct Holder {\n  int size() const { return 1; }\n};\n",
		"b.cc":      "struct Other {\n  int size() const { return 2; }\n};\n",
		"caller.cc": "#include <vector>\nint use(const std::vector<int>& v) {\n  return v.size();\n}\n",
	})
	r.assertFreshParity(t, "initial")

	r.write(t, "b.cc", "struct Other {\n  int capacity() const { return 2; }\n};\n")
	r.update(t)

	if got := r.edgeState(t, "caller.cc", "v.size"); strings.Contains(got, ".cc:") {
		t.Fatalf("a receiver-qualified call bound a project symbol after a removal: %s", got)
	}
	r.assertFreshParity(t, "after removal")
}

// P7: reconsideration goes through the resolver, so the production/test
// preference still applies to a name a removal just woke up.
func TestRemovedDeclarationKeepsTestShadowPreference(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"helpers_a.py":      "def Foo():\n    return 1\n",
		"helpers_b.py":      "def Foo():\n    return 2\n",
		"test_helpers.py":   "def Foo():\n    return 3\n",
		"main.py":           pyCaller,
		"tests/test_use.py": "from helpers_a import *\n\n\ndef test_run():\n    return Foo()\n",
	})
	r.write(t, "helpers_b.py", "def Bar():\n    return 2\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
		t.Fatalf("a production caller facing one production and one test Foo must bind the production one, got %s", got)
	}
	if got := r.edgeState(t, filepath.ToSlash(filepath.Join("tests", "test_use.py")), "Foo"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("a test caller facing two candidates must stay unresolved, got %s", got)
	}
	r.assertFreshParity(t, "after removal with a test declaration")
}

// P22.9: uniqueness and visibility are separate questions. Removing a competing
// class declaration makes the name unique, but a caller that neither declares
// nor imports the survivor still may not bind it.
func TestRemovedDeclarationDoesNotBypassTypeScope(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"models_a.py": "class Widget:\n    pass\n",
		"models_b.py": "class Widget:\n    pass\n",
		// No import of either module: repository-global uniqueness is not scope
		// evidence for a class name.
		"main.py": "def run():\n    return Widget()\n",
	})
	r.assertFreshParity(t, "initial")

	r.write(t, "models_b.py", "class Gadget:\n    pass\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Widget"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("an unimported class bound after a removal made it unique: %s", got)
	}
	r.assertFreshParity(t, "after removal")
}

// The positive control for the test above: the import makes the survivor
// visible, so the removal is exactly what makes the edge decidable, and the
// update must notice.
//
// The import is a wildcard because P22.26 declines to claim that form -- what
// `from x import *` publishes is `__all__`, which the syntax does not state --
// so the decision stays with the repository-wide type-scope rule this test is
// the control for. The explicit form is covered by
// TestPythonImportScopeLifecycle, where the Python pass owns it outright.
func TestRemovedDeclarationResolvesImportedTypeTarget(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"models_a.py": "class Widget:\n    pass\n",
		"models_b.py": "class Widget:\n    pass\n",
		"main.py":     "from models_a import *\n\n\ndef run():\n    return Widget()\n",
	})
	if got := r.edgeState(t, "main.py", "Widget"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("initial state: want unresolved, got %s", got)
	}

	r.write(t, "models_b.py", "class Gadget:\n    pass\n")
	r.update(t)

	if got := r.edgeState(t, "main.py", "Widget"); !strings.Contains(got, "models_a.py") {
		t.Fatalf("an imported, now-unique class must bind: %s", got)
	}
	r.assertFreshParity(t, "after removal")
}

// A run whose only change is a deletion has no changed path to dispatch on. It
// must still reconsider, on the full-index shape as well as the update shapes --
// otherwise `codegraph index` over a tree that only lost a file would leave the
// graph where the deletion found it.
func TestFullIndexAfterDeletionOnlyStillReconsiders(t *testing.T) {
	r := newLifecycleRepo(t, ambiguousPythonTree())
	r.remove(t, "helpers_b.py")
	if _, err := r.idx.Index(r.ctx, Options{RepoRoot: r.root, ScanKind: "index"}); err != nil {
		t.Fatalf("index: %v", err)
	}
	if got := r.edgeState(t, "main.py", "Foo"); !strings.Contains(got, "helpers_a.py") {
		t.Fatalf("deletion-only full index: want a binding to helpers_a.Foo, got %s", got)
	}
	r.assertFreshParity(t, "deletion-only full index")
}

func TestJavaDotSuffixFreshParityAcrossTargetStates(t *testing.T) {
	const caller = "class Caller { void run() { A.B.C.m(); } }\n"
	const target = "class A { class B { class C { static void m() {} } } }\n"
	const renamed = "class X { class Y { class Z { static void m() {} } } }\n"

	r := newLifecycleRepo(t, tree{"Caller.java": caller, "Target.java": target})
	if got := r.edgeState(t, "Caller.java", "A.B.C.m"); !strings.Contains(got, "Target.java") || !strings.Contains(got, "java_package_scope/high") {
		t.Fatalf("unique dot-suffix state: %s", got)
	}
	r.assertFreshParity(t, "unique")

	r.write(t, "Competitor.java", target)
	r.update(t, "Competitor.java")
	if got := r.edgeState(t, "Caller.java", "A.B.C.m"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("competitor should make dot-suffix ambiguous: %s", got)
	}
	r.assertFreshParity(t, "competitor added")

	r.remove(t, "Competitor.java")
	r.update(t, "Competitor.java")
	if got := r.edgeState(t, "Caller.java", "A.B.C.m"); !strings.Contains(got, "Target.java") || !strings.Contains(got, "java_package_scope/high") {
		t.Fatalf("competitor removal should recover dot-suffix: %s", got)
	}
	r.assertFreshParity(t, "competitor removed")

	r.remove(t, "Target.java")
	r.update(t, "Target.java")
	if got := r.edgeState(t, "Caller.java", "A.B.C.m"); strings.Contains(got, "Target.java") {
		t.Fatalf("deleted target survived: %s", got)
	}
	r.assertFreshParity(t, "target deleted")

	r.write(t, "Target.java", target)
	r.update(t, "Target.java")
	if got := r.edgeState(t, "Caller.java", "A.B.C.m"); !strings.Contains(got, "Target.java") {
		t.Fatalf("target recreation should restore dot-suffix: %s", got)
	}

	r.write(t, "Target.java", renamed)
	r.update(t, "Target.java")
	if got := r.edgeState(t, "Caller.java", "A.B.C.m"); strings.Contains(got, "Target.java") {
		t.Fatalf("renamed target retained old binding: %s", got)
	}
	r.assertFreshParity(t, "target renamed")
}

func TestJavaPackageConstructorIncrementalMatrix(t *testing.T) {
	tests := []struct {
		name   string
		base   tree
		mutate func(*lifecycleRepo, *testing.T)
		want   string
	}{
		{"A same-class", tree{"A.java": "class A { void helper() {}\nvoid run() { helper(); }\n}"}, func(*lifecycleRepo, *testing.T) {}, "A.java"},
		{"B same-package", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "a/C.java": "package a; class C { void x() {\n Foo.run();\n } }"}, func(*lifecycleRepo, *testing.T) {}, "a/Foo.java"},
		{"C import added", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "b/C.java": "package b; class C { void x() {\n Foo.run();\n } }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b/C.java", "package b; import a.Foo; class C { void x() {\n Foo.run();\n } }")
			r.update(t, "b/C.java")
		}, "a/Foo.java"},
		{"D import removed", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "b/C.java": "package b; import a.Foo; class C { void x() {\n Foo.run();\n } }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "b/C.java", "package b; class C { void x() {\n Foo.run();\n } }")
			r.update(t, "b/C.java")
		}, ":: [/]"},
		{"E wildcard competitor", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "b/C.java": "package b; import a.*; class C { void x() {\n Foo.run();\n } }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "c/Foo.java", `package c; public class Foo { public static void run() {} }`)
			r.write(t, "b/C.java", "package b; import a.*; import c.*; class C { void x() {\n Foo.run();\n } }")
			r.update(t, "c/Foo.java", "b/C.java")
		}, ":: [/]"},
		{"F wildcard competitor removed", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "c/Foo.java": `package c; public class Foo { public static void run() {} }`, "b/C.java": "package b; import a.*; import c.*; class C { void x() {\n Foo.run();\n } }"}, func(r *lifecycleRepo, t *testing.T) { r.remove(t, "c/Foo.java"); r.update(t, "c/Foo.java") }, "a/Foo.java"},
		{"G static lifecycle", tree{"a/U.java": `package a; public class U { public void run() {} }`, "b/C.java": `package b; import static a.U.run; class C { void x() { run(); } }`}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/U.java", `package a; public class U { public static void run() {} }`)
			r.update(t, "a/U.java")
		}, "a/U.java"},
		{"H package changed", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "a/C.java": `package a; class C { void x() { Foo.run(); } }`}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/Foo.java", `package b; public class Foo { public static void run() {} }`)
			r.update(t, "a/Foo.java")
		}, ":: [/]"},
		{"I type renamed", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "a/C.java": `package a; class C { void x() { Foo.run(); } }`}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/Foo.java", `package a; public class Bar { public static void run() {} }`)
			r.update(t, "a/Foo.java")
		}, ":: [/]"},
		{"J member deleted", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "a/C.java": `package a; class C { void x() { Foo.run(); } }`}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/Foo.java", `package a; public class Foo { }`)
			r.update(t, "a/Foo.java")
		}, ":: [/]"},
		{"K constructor added", tree{"a/Foo.java": `package a; public class Foo { }`, "a/C.java": "package a; class C { void x() {\n new Foo();\n } }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/Foo.java", `package a; public class Foo { public Foo() {} }`)
			r.update(t, "a/Foo.java")
		}, "a/Foo.java"},
		{"L constructor overload ambiguity", tree{"a/Foo.java": `package a; public class Foo { public Foo(int x) {} }`, "a/C.java": "package a; class C { void x() {\n new Foo(1);\n } }"}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/Foo.java", `package a; public class Foo { public Foo(int x) {} public Foo(String x) {} }`)
			r.update(t, "a/Foo.java")
		}, ":: [/]"},
		{"M visibility changed", tree{"a/Foo.java": `package a; public class Foo { public static void run() {} }`, "b/C.java": `package b; import a.Foo; class C { void x() { Foo.run(); } }`}, func(r *lifecycleRepo, t *testing.T) {
			r.write(t, "a/Foo.java", `package a; public class Foo { static void run() {} }`)
			r.update(t, "a/Foo.java")
		}, ":: [/]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tc.base)
			tc.mutate(r, t)
			r.assertFreshParity(t, tc.name)
			got := r.projection(t)
			matched := false
			for _, line := range got {
				if strings.Contains(line, `-calls->`) || strings.Contains(line, `-constructs->`) {
					if strings.Contains(line, tc.want) {
						matched = true
					}
				}
			}
			if !matched {
				t.Fatalf("%s: expected %q in %v", tc.name, tc.want, got)
			}
		})
	}
}

// TestRustCrateLifecycleParityAcrossCrates walks a two-crate repository through
// the transitions that move crate membership -- declaration added, declaration
// removed, target edited, module moved -- and demands a fresh index of the same
// tree after every one of them. Crate membership is derived state, so a
// transition that leaves it stale shows up here as a binding the fresh index
// does not make.
func TestRustCrateLifecycleParityAcrossCrates(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"src/lib.rs":    "mod util; mod caller; fn run() { crate::util::helper(); }",
		"src/util.rs":   "pub fn helper() {}",
		"src/caller.rs": "use crate::util::helper; fn go() { helper(); }",
		"alt/main.rs":   "mod util; fn run() { crate::util::helper(); }",
		"alt/util.rs":   "pub fn helper() {}",
	})
	r.assertFreshParity(t, "initial")
	assertRustResolved(t, r, "src/caller.rs", "helper", "src/util.rs")
	assertRustResolved(t, r, "alt/main.rs", "crate::util::helper", "alt/util.rs")

	// A declaration added in one crate.
	r.write(t, "src/extra.rs", "pub fn extra() {}")
	r.write(t, "src/lib.rs", "mod util; mod caller; mod extra; fn run() { crate::util::helper(); crate::extra::extra(); }")
	r.update(t, "src/extra.rs", "src/lib.rs")
	r.assertFreshParity(t, "declaration added")
	assertRustResolved(t, r, "src/lib.rs", "crate::extra::extra", "src/extra.rs")

	// A declaration removed: the file stays on disk but leaves the crate.
	r.write(t, "src/lib.rs", "mod caller; mod extra; fn run() { crate::util::helper(); crate::extra::extra(); }")
	r.update(t, "src/lib.rs")
	r.assertFreshParity(t, "declaration removed")
	assertRustUnresolved(t, r, "src/lib.rs", "crate::util::helper")
	assertRustResolved(t, r, "alt/main.rs", "crate::util::helper", "alt/util.rs")

	// The same declaration restored: membership must come back.
	r.write(t, "src/lib.rs", "mod util; mod caller; mod extra; fn run() { crate::util::helper(); crate::extra::extra(); }")
	r.update(t, "src/lib.rs")
	r.assertFreshParity(t, "declaration restored")
	assertRustResolved(t, r, "src/lib.rs", "crate::util::helper", "src/util.rs")

	// A target edited inside one crate.
	r.write(t, "alt/util.rs", "pub fn helper() {} pub fn second() {}")
	r.update(t, "alt/util.rs")
	r.assertFreshParity(t, "target edited")

	// A module moved between directories, which is also a move between crates.
	r.remove(t, "src/extra.rs")
	r.write(t, "alt/extra.rs", "pub fn extra() {}")
	r.write(t, "src/lib.rs", "mod util; mod caller; fn run() { crate::util::helper(); }")
	r.write(t, "alt/main.rs", "mod util; mod extra; fn run() { crate::util::helper(); crate::extra::extra(); }")
	r.update(t)
	r.assertFreshParity(t, "module moved between crates")
	assertRustResolved(t, r, "alt/main.rs", "crate::extra::extra", "alt/extra.rs")
}

// TestUpdateLifecycleMovesSymbolOutputVisibility pins the F6A3 contract through
// the real indexer path rather than a hand-marked fixture: a symbol is visible
// to direct symbol output while its file is indexed, absent once the file is
// removed and the update run has marked it deleted, and visible again when the
// file comes back.
func TestUpdateLifecycleMovesSymbolOutputVisibility(t *testing.T) {
	const helper = "def Renew():\n    return 1\n"
	r := newLifecycleRepo(t, tree{"helpers_a.py": helper, "main.py": pyCaller})

	visible := func(stage string, want bool) {
		t.Helper()
		syms, err := r.store.FindSymbolExact(r.ctx, r.repoID, "Renew", 50, 0)
		if err != nil {
			t.Fatalf("%s: FindSymbolExact: %v", stage, err)
		}
		got := false
		for _, sym := range syms {
			if sym.FilePath == "helpers_a.py" {
				got = true
			}
		}
		if got != want {
			t.Fatalf("%s: exact symbol visible = %v, want %v", stage, got, want)
		}
		found, err := r.store.SearchSymbolsResult(r.ctx, r.repoID, "Renew", 50, 0)
		if err != nil {
			t.Fatalf("%s: SearchSymbolsResult: %v", stage, err)
		}
		if found.Matched != want {
			t.Fatalf("%s: search Matched = %v, want %v", stage, found.Matched, want)
		}
		graphSymbols, graphEdges, err := r.store.GraphSnapshot(r.ctx, r.repoID, "", 2)
		if err != nil {
			t.Fatalf("%s: GraphSnapshot: %v", stage, err)
		}
		graphHasRenew := false
		for _, sym := range graphSymbols {
			if sym.FilePath == "helpers_a.py" && sym.Name == "Renew" {
				graphHasRenew = true
			}
		}
		if graphHasRenew != want {
			t.Fatalf("%s: graph Renew visible = %v, want %v", stage, graphHasRenew, want)
		}
		stats, err := r.store.Stats(r.ctx, r.repoID)
		if err != nil {
			t.Fatalf("%s: Stats: %v", stage, err)
		}
		if stats.Symbols != int64(len(graphSymbols)) || stats.Edges != int64(len(graphEdges)) {
			t.Fatalf("%s: Stats/GraphSnapshot mismatch: stats=%+v graph=%d/%d", stage, stats, len(graphSymbols), len(graphEdges))
		}
		trace, err := r.store.TraceDependenciesResult(r.ctx, r.repoID, "Renew", "downstream", 1, 50, 0)
		if err != nil {
			t.Fatalf("%s: TraceDependenciesResult: %v", stage, err)
		}
		if trace.TargetFound != want {
			t.Fatalf("%s: trace TargetFound = %v, want %v", stage, trace.TargetFound, want)
		}
	}

	visible("indexed", true)
	r.remove(t, "helpers_a.py")
	r.update(t)
	visible("after deletion", false)
	r.write(t, "helpers_a.py", helper)
	r.update(t)
	visible("after re-add", true)
}

func TestRustNestedUseTreeIncrementalParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"lib.rs":    "mod a; mod b; mod caller;",
		"a.rs":      "pub fn helper() {}",
		"b.rs":      "pub fn helper() {}",
		"caller.rs": "use crate::{a::{helper as selected}, b::{helper as other}}; fn run() { selected(); other(); }",
	})
	assertRustResolved(t, r, "caller.rs", "selected", "a.rs")
	assertRustResolved(t, r, "caller.rs", "other", "b.rs")
	r.write(t, "caller.rs", "use crate::{a::{helper as other}, b::{helper as selected}}; fn run() { selected(); other(); }")
	r.update(t, "caller.rs")
	assertRustResolved(t, r, "caller.rs", "selected", "b.rs")
	assertRustResolved(t, r, "caller.rs", "other", "a.rs")
	r.assertFreshParity(t, "nested Rust use aliases changed")
	// A stored older profile must refresh unchanged source and converge once.
	raw, err := sql.Open(store.SQLiteDriverName(), r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE files SET parser_profile = 'treesitter:rust:v2' WHERE repo_id = ? AND language = 'rust'", r.repoID); err != nil {
		t.Fatal(err)
	}
	// Simulate v2's incomplete nested-use evidence, not only an old profile tag.
	if _, err := raw.Exec("DELETE FROM scope_import_evidence WHERE repo_id = ? AND language = 'rust'", r.repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE edges SET dst_symbol_id = NULL, resolution_strategy = '', resolution_confidence = '' WHERE repo_id = ?", r.repoID); err != nil {
		t.Fatal(err)
	}
	summary := r.update(t)
	if summary.FilesIndexed != 4 || len(summary.ParserProfileLanguages) != 1 || summary.ParserProfileLanguages[0] != "rust" {
		t.Fatalf("profile update = %+v", summary)
	}
	assertRustResolved(t, r, "caller.rs", "selected", "b.rs")
	assertRustResolved(t, r, "caller.rs", "other", "a.rs")
	r.assertFreshParity(t, "unchanged Rust profile upgrade")
	if again := r.update(t); again.FilesIndexed != 0 || len(again.ParserProfileLanguages) != 0 {
		t.Fatalf("second update = %+v", again)
	}
}

func TestRustNestedUseTreePathSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, source, call, target string
		files                      tree
	}{
		{"self", "caller.rs", "selected", "caller/local.rs", tree{
			"lib.rs": "mod caller;", "caller.rs": "mod local; use self::{local::{helper as selected}}; fn run() { selected(); }", "caller/local.rs": "pub fn helper() {}",
		}},
		{"super", "caller.rs", "selected", "a.rs", tree{
			"lib.rs": "mod a; mod caller;", "a.rs": "pub fn helper() {}", "caller.rs": "use super::{a::{helper as selected}}; fn run() { selected(); }",
		}},
		{"repeated super", "caller/inner.rs", "selected", "a.rs", tree{
			"lib.rs": "mod a; mod caller;", "a.rs": "pub fn helper() {}", "caller/mod.rs": "mod inner;", "caller/inner.rs": "use super::super::{a::{helper as selected}}; fn run() { selected(); }",
		}},
		{"glob", "caller.rs", "helper", "a.rs", tree{
			"lib.rs": "mod a; mod caller;", "a.rs": "pub fn helper() {}", "caller.rs": "use crate::{a::{*}}; fn run() { helper(); }",
		}},
		{"ambiguous glob", "caller.rs", "helper", "", tree{
			"lib.rs": "mod a; mod b; mod caller;", "a.rs": "pub fn helper() {}", "b.rs": "pub fn helper() {}", "caller.rs": "use crate::{a::{*}, b::{*}}; fn run() { helper(); }",
		}},
		{"malformed", "caller.rs", "selected", "", tree{
			"lib.rs": "mod a; mod caller;", "a.rs": "pub fn helper() {}", "caller.rs": "use crate::{a::{helper as selected}; fn run() { selected(); }",
		}},
		{"unnamed alias", "caller.rs", "helper", "", tree{
			"lib.rs": "mod a; mod caller;", "a.rs": "pub fn helper() {}", "caller.rs": "use crate::{a::{helper as _}}; fn run() { helper(); }",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tc.files)
			check := func() {
				if tc.target == "" {
					assertRustUnresolved(t, r, tc.source, tc.call)
				} else {
					assertRustResolved(t, r, tc.source, tc.call, tc.target)
				}
			}
			check()
			r.write(t, tc.source, tc.files[tc.source]+"\n// update\n")
			r.update(t, tc.source)
			check()
			r.assertFreshParity(t, tc.name)
		})
	}
}

// Call-free roots must still seed discovery when a profile refresh rewrites all
// Rust scope evidence in more than one crate.
func TestRustMultiCrateProfileConvergence(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"tests/util.rs":        "pub struct Dir;\nimpl Dir { pub fn new() {} }\nfn setup() { Dir::new(); }\n",
		"first/src/lib.rs":     "mod caller;",
		"first/src/caller.rs":  "pub fn helper_first() {}\nfn run() { helper_first(); }\n",
		"second/src/lib.rs":    "mod caller;",
		"second/src/caller.rs": "pub fn helper_second() {}\nfn run() { helper_second(); }\n",
	})
	for _, crate := range []string{"first", "second"} {
		assertRustResolved(t, r, crate+"/src/caller.rs", "helper_"+crate, crate+"/src/caller.rs")
	}
	assertRustResolved(t, r, "tests/util.rs", "Dir::new", "tests/util.rs")
	db, err := sql.Open(store.SQLiteDriverName(), r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE files SET parser_profile='treesitter:rust:v2' WHERE repo_id=?", r.repoID); err != nil {
		t.Fatal(err)
	}
	summary := r.update(t)
	if summary.FilesIndexed != 5 {
		t.Fatalf("profile refresh = %+v", summary)
	}
	for _, crate := range []string{"first", "second"} {
		assertRustResolved(t, r, crate+"/src/caller.rs", "helper_"+crate, crate+"/src/caller.rs")
	}
	assertRustResolved(t, r, "tests/util.rs", "Dir::new", "tests/util.rs")
	var root string
	if err := db.QueryRow("SELECT e.crate_root FROM file_scope_evidence e JOIN files f ON f.id=e.file_id WHERE f.path='tests/util.rs'").Scan(&root); err != nil || root != "" {
		t.Fatalf("rootless file membership = %q, %v", root, err)
	}
	r.assertFreshParity(t, "two call-free crate roots and rootless same-file target after profile refresh")
	if again := r.update(t); again.FilesIndexed != 0 {
		t.Fatalf("second update = %+v", again)
	}
}

// crateRoots renders every file's persisted crate membership as path=root.
func crateRoots(t *testing.T, dbPath string) []string {
	t.Helper()
	db, err := sql.Open(store.SQLiteDriverName(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT f.path,e.crate_root FROM file_scope_evidence e JOIN files f ON f.id=e.file_id ORDER BY f.path")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var path, root string
		if err := rows.Scan(&path, &root); err != nil {
			t.Fatal(err)
		}
		out = append(out, path+"="+root)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// An update that re-reads every file must not stamp the one crate it finds on
// files the crate never declared: a non-Rust file, an undeclared Rust file in
// the crate's directory and one outside it keep the empty membership a fresh
// index gives them.
func TestRustCrateRootStaysOnProvenMembersAfterTouchUpdate(t *testing.T) {
	files := tree{
		"rust/src/lib.rs":          "mod util;\npub fn run() { crate::util::helper(); }\n",
		"rust/src/util.rs":         "pub fn helper() {}\n",
		"rust/src/orphan.rs":       "fn go() { crate::util::helper(); }\n",
		"rust/src/unused.rs":       "pub fn unused() {}\n",
		"src/rust/serializer_c.rs": "fn go() { crate::util::helper(); }\n",
		"src/rust/serialize.rs":    "pub fn serialize(x: i32) -> i32 { x }\n",
		"java/App.java":            "class App { void m() {} }\n",
	}
	r := newLifecycleRepo(t, files)
	check := func(step string) {
		t.Helper()
		fresh := newLifecycleRepo(t, r.currentTree(t))
		if got, want := strings.Join(crateRoots(t, r.dbPath), "\n"), strings.Join(crateRoots(t, fresh.dbPath), "\n"); got != want {
			t.Fatalf("%s: crate_root after update:\n%s\nfresh:\n%s", step, got, want)
		}
		r.assertFreshParity(t, step)
		assertRustResolved(t, r, "rust/src/lib.rs", "crate::util::helper", "rust/src/util.rs")
		assertRustUnresolved(t, r, "src/rust/serializer_c.rs", "crate::util::helper")
		assertRustUnresolved(t, r, "rust/src/orphan.rs", "crate::util::helper")
	}
	for rel, content := range files {
		r.write(t, rel, content+"\n")
	}
	r.update(t)
	check("touch every file")

	// A batch with no Rust edge in it never reaches the edge pass that
	// recomputes membership.
	for _, rel := range []string{"rust/src/unused.rs", "src/rust/serialize.rs", "java/App.java"} {
		r.write(t, rel, files[rel]+"\n\n")
	}
	r.update(t)
	check("touch edge-free files")

	// An out-of-crate file that gains a crate-relative call is not compiled
	// as part of the crate, so the call stays unresolved.
	r.write(t, "src/rust/serialize.rs", "pub fn serialize(x: i32) -> i32 { crate::util::helper(); x }\n")
	r.update(t)
	check("out-of-crate call added")
	assertRustUnresolved(t, r, "src/rust/serialize.rs", "crate::util::helper")
}

// A crate with no calls selects no Rust edge, so no edge pass recomputes its
// membership after an update; the discovered root must still not be persisted
// on files no `mod` declaration reaches.
func TestRustCrateRootWithoutRustEdgesMatchesFreshIndex(t *testing.T) {
	files := tree{
		"rust/src/lib.rs":    "mod util;\n",
		"rust/src/util.rs":   "pub fn helper() {}\n",
		"rust/src/unused.rs": "pub fn unused() {}\n",
		"other/x.rs":         "pub fn x() {}\n",
	}
	r := newLifecycleRepo(t, files)
	check := func(step string) {
		t.Helper()
		fresh := newLifecycleRepo(t, r.currentTree(t))
		if got, want := strings.Join(crateRoots(t, r.dbPath), "\n"), strings.Join(crateRoots(t, fresh.dbPath), "\n"); got != want {
			t.Fatalf("%s: crate_root after update:\n%s\nfresh:\n%s", step, got, want)
		}
		r.assertFreshParity(t, step)
	}
	for rel, content := range files {
		r.write(t, rel, content+"\n")
	}
	r.update(t)
	check("touch every file")

	r.write(t, "other/x.rs", "pub fn x() { crate::util::helper(); crate::unused::unused(); }\n")
	r.update(t, "other/x.rs")
	check("crate-relative calls added outside the crate")
	assertRustUnresolved(t, r, "other/x.rs", "crate::util::helper")
	assertRustUnresolved(t, r, "other/x.rs", "crate::unused::unused")
}
