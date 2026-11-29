//go:build cgo

package treesitter

import "github.com/isink17/codegraph/internal/parser"

// Profiles for the tree-sitter adapters. Every one of them builds a call
// graph, which is the capability the non-cgo fallbacks lose for nine of these
// languages. See parser.Profile for when to bump a version suffix.

// Go v2 records initializer calls on local bindings, single function result
// types, and edges for selector calls made directly on a call result. v3
// records the package clause and build constraint. v4 adds the type parameter
// list to function and type signatures. v5 records a non-generic type alias
// (`type A = B`) as a type symbol, as go/ast always did, and prefixes every
// alias's signature with `= `. v6 records every name of a multi-name var or
// const spec (`var a, b int`), not only the first, and no longer records a var
// or const declared in a function literal that initializes a package value.
func (a *GoAdapter) Profile() parser.Profile {
	return parser.NewProfile("go", "treesitter:go:v6", true)
}

// HCL v2 reads references inside operators. Its relationship graph is its
// Terraform `references` edges; it emits no `calls`. It still declares a
// graph, so a repository with Terraform files is not reported as symbols-only
// and a non-cgo reindex, which records no references, is refused as the
// downgrade it is.
func (a *HCLAdapter) Profile() parser.Profile {
	return parser.NewProfile("hcl", "treesitter:hcl:v3", true)
}

// Lua v2 parses with the vendored tree-sitter-grammars v0.3.0 grammar: goto,
// labels and <const>/<close> locals parse, so such files can bind calls, and
// bracket callees (`t[k]()`) no longer get a concatenated name.
func (a *LuaAdapter) Profile() parser.Profile {
	return parser.NewProfile("lua", "treesitter:lua:v4", true)
}

// Scala v4 records declarations, imports and call references, and call edges
// only for bare calls proven to reach a local def of the same file; see
// ScalaAdapter.
func (a *ScalaAdapter) Profile() parser.Profile {
	return parser.NewProfile("scala", "treesitter:scala:v4", true)
}

// Dart v2 parses with the regenerated grammar. v3 adds local function
// symbols and call edges for the bare calls lexical scoping proves; see
// dartLexicalCalls.
func (a *DartAdapter) Profile() parser.Profile {
	return parser.NewProfile("dart", "treesitter:dart:v3", true)
}

// Solidity v1 records syntax-proven declarations, imports and call references.
// Calls remain references only: this adapter emits no call edges or resolutions.
func (a *SolidityAdapter) Profile() parser.Profile {
	return parser.NewProfile("solidity", "treesitter:solidity:v1", false)
}

// Python v2 reads Unicode names (PEP 3131) in the import and local-binding
// evidence it shares with the non-cgo adapter: Unicode imports now bind, Unicode
// locals now shadow, and a nested `def café` no longer binds the fragment `caf`.
// v3 records defs and classes nested under compound statements (if, try, with,
// for, while, match), which v2 skipped along with the calls inside them. v4
// records every name in its NFKC form, the name CPython binds (PEP 3131). v5
// records lambda parameters and match-case captures as local bindings. v6
// records lambdas in a def header's defaults, bodies on a header line and
// class-body bindings. v7 matches a method header's names by their NFKC form. v8 records global/nonlocal names, `del` targets, rebound and decorated class-body names. v9 records decorated module functions and literal module/member writes as negative binding evidence.
func (a *PythonAdapter) Profile() parser.Profile {
	return parser.NewProfile("python", "treesitter:python:v9", true)
}

// Java v14 marks a call whose receiver is a field the calling class declares
// (graph.JavaFieldReceiverEvidence) with the field's declared type.
// Java v13 marks a call whose receiver is a local variable or parameter
// (graph.JavaLocalReceiverEvidence) with the receiver's explicitly declared
// type, records parameter counts on method declarations, and records a type's
// declaration keyword and supertype clauses as its signature.
// Java v12 adds source-only JVM declaration and callable type syntax evidence;
// it does not change edge resolution. Java v11 marks a bare call in a class
// that, with every class enclosing it, spells no supertype
// (graph.JavaNoSupertypeCallEvidence); only such a call may bind a static
// import, since an inherited method of that name would shadow it.
//
// Java v10 reads imports from their syntax nodes: a package whose name begins
// with "static" keeps it (v9 recorded `import staticpkg.Bag;` as pkg.Bag), and
// `static` followed by a tab, newline or comment, or comments and whitespace
// inside the name, no longer change the import.
// v9 marks an unqualified construction in a class that, with every
// class enclosing it, spells no supertype (graph.JavaNoInheritedTypeEvidence),
// so a member type declared elsewhere no longer blocks the package or import
// type of that name.
// Java v8 records the column each edge starts at, so the store credits an
// edge to the method whose body holds it when several methods share a line.
// v7 marks a construction of a member type the calling class declares
// (graph.JavaOwnMemberTypeEvidence), which binds that member type.
// v6 spells a generic construction's class without its type arguments
// (`new Box<>()` constructs `Box`), so it binds like a raw construction.
// v5 marks bare and `this.` calls inside anonymous, local and
// enum-constant class bodies, whose own members shadow the enclosing class's.
// v4 persists AST argument counts on constructor-call edges and AST
// parameter counts on constructor declarations, so commas inside nested
// calls, literals, lambdas or generic types no longer change a constructor's
// arity. v3 reads the package from the package_declaration node instead of the
// first `package x;` spelled anywhere in the raw text, so a comment or string
// can no longer name it; the package prefixes every qualified name and stable
// key. v2 persists direct AST argument counts on method-invocation edges.
func (a *JavaAdapter) Profile() parser.Profile {
	if a.legacyPackage {
		return parser.NewProfile("java", "treesitter:java:v2", true)
	}
	if a.legacyArity {
		return parser.NewProfile("java", "treesitter:java:v3", true)
	}
	if a.legacyNestedScope {
		return parser.NewProfile("java", "treesitter:java:v4", true)
	}
	if a.legacyGenericConstruction {
		return parser.NewProfile("java", "treesitter:java:v5", true)
	}
	if a.legacyOwnMember {
		return parser.NewProfile("java", "treesitter:java:v6", true)
	}
	if a.legacyLineOnly {
		return parser.NewProfile("java", "treesitter:java:v7", true)
	}
	if a.legacyNoInherited {
		return parser.NewProfile("java", "treesitter:java:v8", true)
	}
	if a.legacyImportText {
		return parser.NewProfile("java", "treesitter:java:v9", true)
	}
	if a.legacyCallSupertype {
		return parser.NewProfile("java", "treesitter:java:v10", true)
	}
	if a.legacyReceiverType {
		return parser.NewProfile("java", "treesitter:java:v12", true)
	}
	if a.legacyFieldReceiver {
		return parser.NewProfile("java", "treesitter:java:v13", true)
	}
	return parser.NewProfile("java", "treesitter:java:v14", true)
}

// Kotlin v15 records Kotlin call arity and primary-constructor evidence for
// conservative class construction. Kotlin v14 marks `this.member()` calls inside receiver-changing lambdas and
// extension functions as unproven receiver evidence. Kotlin v12 persists
// source-only JVM type declarations, aliases and callable
// type syntax; it does not change edge resolution. Kotlin v11 refuses duplicate
// package headers recovered as expressions.
// v10 reads the package from the package_header node instead of the
// first raw-text line starting with `package x`, so a comment or a multi-line
// string can no longer name it; the package prefixes every qualified name and
// stable key. v9 structurally recovers one swallowed declaration: an annotated
// top-level `private fun N() { ... }` the grammar parsed as an expression
// becomes an ordinary private function whose file keeps its facade, and the
// two call nodes spelling its head are no longer extracted as calls. v8
// derives declaration visibility from the structured visibility_modifier
// children of the declaration's modifiers, rather than from source text an
// annotation argument could truncate (`@A(x = 1) private fun`) or contaminate
// (`@Suppress("private") fun`). v7 structurally recovers a proven detached
// top-level annotation run before modifier-less fun/object declarations: the
// file keeps its facade and the declaration persists the recovered
// annotations in its signature and its JVM name and arity evidence. v6
// persisted declaration-level @JvmName evidence and suppressed a .kt facade
// whose root holds anything but preamble and declaration syntax. Unchanged
// Kotlin source can now persist different facts.
func (a *KotlinAdapter) Profile() parser.Profile {
	switch a.legacy {
	case 6:
		return parser.NewProfile("kotlin", "treesitter:kotlin:v6", true)
	case 8:
		return parser.NewProfile("kotlin", "treesitter:kotlin:v8", true)
	case 9:
		return parser.NewProfile("kotlin", "treesitter:kotlin:v9", true)
	}
	return parser.NewProfile("kotlin", "treesitter:kotlin:v15", true)
}

// C# v5 reads using directives from their syntax tokens: a namespace whose
// name begins with "static" keeps it (v4 recorded `using staticns;` as ns),
// and `static` followed by a tab, newline or comment is a static using.
// C# v6 records a type's base list as its signature, so the resolver can tell
// when an inherited member may preempt a using static directive.
func (a *CSharpAdapter) Profile() parser.Profile {
	if a.legacyImportText {
		return parser.NewProfile("csharp", "treesitter:csharp:v4", true)
	}
	if a.legacyNoBaseList {
		return parser.NewProfile("csharp", "treesitter:csharp:v5", true)
	}
	return parser.NewProfile("csharp", "treesitter:csharp:v6", true)
}

// TypeScript v2 marks a call whose first name a parameter, local, catch
// parameter or nested declaration binds (graph.TypeScriptCallLocalBindingEvidence);
// unchanged bytes persist a different edge evidence, so every TypeScript file
// has to reach the parser again.
func (a *TypeScriptAdapter) Profile() parser.Profile {
	return parser.NewProfile("typescript", "treesitter:typescript:v2", true)
}

// Rust v7 reads an inner #![cfg] (or a cfg_attr that may expand to one) on a
// file, an inline module, a function, impl or trait body like an outer #[cfg]:
// the file's imports, child modules and items are unproven and its calls stay
// unresolved; imports inside a cfg-gated inline module are no longer recorded.
// Unchanged bytes persist different evidence, so every Rust file has to reach
// the parser again.
// Rust v6 marks a qualified call whose first path segment an enclosing
// function, impl or trait declares as a generic type parameter
// (graph.RustCallBlockScopeEvidence); unchanged bytes persist a different edge
// evidence, so every Rust file has to reach the parser again.
// Rust v5 records module-level const, static, extern-block items and item
// macro invocations (graph.RustValueItem), which can shadow a glob-imported
// function; unchanged bytes persist different evidence, so every Rust file has
// to reach the parser again.
// Rust v4 marks a call whose first path segment a block around it declares
// (graph.RustCallBlockScopeEvidence); unchanged bytes persist a different
// edge evidence, so every Rust file has to reach the parser again.
// Rust v3 extracts nested use groups recursively from the syntax tree and
// refuses malformed declarations instead of persisting guessed import paths.
// Rust v2 changes rust_module_evidence.external_path from a checkout-absolute
// candidate path to the candidate stem relative to the declaring file's
// directory. Unchanged bytes persist a different row, and the resolver joins
// the new spelling exactly, so every Rust file has to reach the parser again.
func (a *RustAdapter) Profile() parser.Profile {
	return parser.NewProfile("rust", "treesitter:rust:v7", true)
}

// Ruby v7 emits an argument-less bare identifier inside a method as an
// implicit-receiver call when the method declares no local of that name.
// Unchanged bytes now persist new call edges and references, so every Ruby
// file has to reach the parser again.
//
// Ruby v6 records a `def` passed as the only argument of a visibility modifier
// (`private def run`, `private_class_method def self.build`, `module_function
// def tool`) as the method it defines, with its body's calls, and no longer
// emits the wrapper call as an edge of that method. Unchanged bytes now persist
// new symbols, edges and visibility facts, so every Ruby file has to reach the
// parser again.
// Ruby v5 adds constant identity and visibility facts. Ruby v4 adds P22.48 singleton visibility: `def self.run` and a `class <<
// self` body under the default state are stated public, a bare `private` /
// `protected` inside `class << self` is carried on the method symbol, and
// `private_class_method` / `public_class_method` / a named `private` inside
// `class << self` are persisted as `ruby_singleton_visibility` scope facts,
// with `ruby_singleton_visibility_unknown` for dynamic argument forms and
// `module_function`. Those are new facts for the same bytes -- a repository
// indexed under v3 has no visibility at all and would let a constant receiver
// bind a private singleton method -- so the profile has to say so.
//
// Ruby v3 added P22.47 call-edge safety on top of the v2 semantic identities
// (module/class/method qnames, lexical-parent facts, receiver evidence and
// operator spelling, nested-eigenclass fail-closed): an assignment target is no
// longer emitted as a call to the reader it is spelled after, a `def` nested in
// a block no longer contributes calls to the enclosing method, and a block that
// rebinds `self` no longer contributes lexical-self calls. Those are fewer,
// different call edges for the same bytes, so the profile has to say so --
// otherwise a repository indexed under v2 would keep edges this parser refuses
// to emit and never reparse.
func (a *RubyAdapter) Profile() parser.Profile {
	return parser.NewProfile("ruby", "treesitter:ruby:v7", true)
}
func (a *SwiftAdapter) Profile() parser.Profile {
	return parser.NewProfile("swift", "treesitter:swift:v7", true)
}
func (a *PHPAdapter) Profile() parser.Profile {
	return parser.NewProfile("php", "treesitter:php:v4", true)
}

// C++ v2 no longer marks a static member function defined in its class body
// as file-local, so it can bind from another file that includes it. v3 adds
// Metal/CUDA preprocessing and routes their file extensions through this
// adapter; CUDA-bearing ordinary C++ headers are reparsed as well.
func (a *CppAdapter) Profile() parser.Profile {
	return parser.NewProfile("cpp", "treesitter:cpp:v3", true)
}
