package graph

type Repo struct {
	ID            int64  `json:"id"`
	RootPath      string `json:"root_path"`
	CanonicalPath string `json:"canonical_path"`
}

type Position struct {
	StartLine int `json:"start_line"`
	StartCol  int `json:"start_col"`
	EndLine   int `json:"end_line"`
	EndCol    int `json:"end_col"`
}

type Symbol struct {
	ID            int64  `json:"symbol_id"`
	FileID        int64  `json:"file_id"`
	Language      string `json:"language"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	QualifiedName string `json:"qualified_name"`
	ContainerName string `json:"container_name,omitempty"`
	Signature     string `json:"signature,omitempty"`
	Visibility    string `json:"visibility,omitempty"`
	// Static is nil when the parser cannot prove declaration staticness.
	Static     *bool    `json:"static,omitempty"`
	ArityMin   *int     `json:"arity_min,omitempty"`
	ArityMax   *int     `json:"arity_max,omitempty"`
	Range      Position `json:"range"`
	DocSummary string   `json:"doc_summary,omitempty"`
	StableKey  string   `json:"stable_key"`
	FilePath   string   `json:"file,omitempty"`
}

type Reference struct {
	ID              int64    `json:"reference_id"`
	FileID          int64    `json:"file_id"`
	SymbolID        *int64   `json:"symbol_id,omitempty"`
	Kind            string   `json:"kind"`
	Name            string   `json:"name"`
	QualifiedName   string   `json:"qualified_name,omitempty"`
	ContextSymbolID *int64   `json:"context_symbol_id,omitempty"`
	Range           Position `json:"range"`
}

type Edge struct {
	ID          int64  `json:"edge_id"`
	SrcSymbolID int64  `json:"src_symbol_id"`
	DstSymbolID *int64 `json:"dst_symbol_id,omitempty"`
	DstName     string `json:"dst_name"`
	Kind        string `json:"kind"`
	Evidence    string `json:"evidence,omitempty"`
	FileID      int64  `json:"file_id"`
	Line        int    `json:"line"`
	// Col is the 1-based source column at which the call occurrence starts, or
	// 0 when the parser cannot identify it. Persisted edges keep NULL for 0.
	Col       int  `json:"-"`
	CallArity *int `json:"call_arity,omitempty"`
}

// LuaLocalFunctionEvidence prefixes the evidence of a call edge whose bare
// callee Lua's lexical scoping binds to one `local function` statement of the
// same file. The suffix is that statement's 1-based start line and column.
const LuaLocalFunctionEvidence = "lua:local_function:"

// ScalaLocalFunctionEvidence prefixes the evidence of a call edge whose bare
// callee Scala's scoping binds to one local def of the same file. The suffix
// is that def's 1-based start line and column.
const ScalaLocalFunctionEvidence = "scala:local_function:"

// DartLexicalFunctionEvidence prefixes the evidence of a call edge whose bare
// callee Dart's lexical scoping binds to one local or top-level function of
// the same file. The suffix is that declaration's 1-based start line and
// column.
const DartLexicalFunctionEvidence = "dart:lexical_function:"

// HCLTerraformReferenceEvidence marks a Terraform `references` edge whose
// destination is a static module address (var.X, local.X, module.M, data.T.N,
// T.N). It binds only to the one declaration of that address in the same
// directory.
const HCLTerraformReferenceEvidence = "hcl:terraform_reference"

// HCLTerraformDynamicEvidence marks a Terraform `references` edge whose
// traversal continues through a splat or a non-literal index. It never binds.
const HCLTerraformDynamicEvidence = "hcl:terraform_dynamic"

// PHPMemberCallNestedScopeEvidence marks a PHP $this member call lexically
// inside an executable scope P22.45 does not model as a source symbol.
const PHPMemberCallNestedScopeEvidence = "php:nested_executable_scope"

// JavaCallNestedClassScopeEvidence marks a Java bare or `this.` method call
// lexically inside a class body the adapter does not model as a source owner:
// an anonymous class, an enum constant body, or a type declared inside a
// method, constructor, initializer or lambda. That class's own and inherited
// members shadow the enclosing class's, so the enclosing class must not answer.
const JavaCallNestedClassScopeEvidence = "java:nested_class_scope"

// JavaLocalTypeScopeEvidence marks a Java construction or qualified call
// whose class or owner's first name a local type -- one declared in an
// enclosing method, constructor, initializer or lambda body, or in a class
// body the adapter does not model -- may name. That type is not recorded and
// hides every recorded type of that name, so none may answer.
const JavaLocalTypeScopeEvidence = "java:local_type_scope"

// JavaOwnMemberTypeEvidence marks an unqualified Java construction of a simple
// name directly in a method, constructor or lambda body of a class the adapter
// models, where that class declares a member type of that name and no other
// method or constructor covers the construction's line. The declared member
// type hides every inherited, enclosing, imported and package type of that
// name (JLS 6.4.1, 8.5), so it is the class constructed whatever the class
// extends.
const JavaOwnMemberTypeEvidence = "java:own_member_type"

// JavaNoInheritedTypeEvidence marks an unqualified Java construction of a
// simple name directly in a method, constructor or lambda body of a class the
// adapter models, where that class and every class enclosing it spell no
// extends, implements or interface-extends clause and declare no member type
// of that name, and no other method or constructor covers the construction's
// line. Such a class inherits only from java.lang.Object (or the implicit
// Enum or Record superclass), none of which declares a member type, so no
// inherited member type can hide an import or package type of that name
// (JLS 6.4.1, 8.1.4, 8.5).
const JavaNoInheritedTypeEvidence = "java:no_inherited_member_types"

// JavaNoSupertypeCallEvidence marks an unqualified Java method call in a
// class or interface body whose declaration, with every class or interface
// enclosing it, spells no extends, implements or interface-extends clause.
// Such a class inherits methods only from java.lang.Object, so no other
// inherited method can shadow a static import of that name (JLS 6.4.1,
// 15.12.1). A call without it may have an inherited method in scope.
const JavaNoSupertypeCallEvidence = "java:no_supertype_clause"

// JavaLocalReceiverEvidence marks a Java call `x.m(...)` whose receiver x is
// a local variable or parameter declared in the calling method, constructor
// or lambda before the call. A variable obscures a type of the same name (JLS
// 6.4.2), so x is never a type name. Followed by ";" and a type spelling, the
// declaration states x's type explicitly as that class or interface name with
// its type arguments dropped; alone, the type is not stated (`var`, an
// untyped lambda parameter, a pattern binding), or it is a primitive, an array,
// a union or a type variable, and the call binds nothing.
const JavaLocalReceiverEvidence = "java:local_receiver"

// JavaFieldReceiverEvidence marks a Java call `x.m(...)` or `this.x.m(...)`
// whose receiver x is a field the calling named class's own body declares,
// with no local of that name declared in the calling member. Like a local, x
// is never a type name (JLS 6.4.2). It is always followed by ";" and the
// field's stated class or interface type, type arguments dropped.
const JavaFieldReceiverEvidence = "java:field_receiver"

// KotlinUnprovenThisReceiverEvidence marks a Kotlin `this.member()` call whose
// lexical context may change `this` to a lambda or extension receiver.
const KotlinUnprovenThisReceiverEvidence = "kotlin:unproven_this_receiver"

// KotlinOrdinaryLambdaReceiverEvidence prefixes a standard-library-looking
// helper name whose lambda was proved ordinary by the parser. The store still
// checks repository-wide same-package extension shadowing.
const KotlinOrdinaryLambdaReceiverEvidence = "kotlin:ordinary_lambda_receiver:"

// RustCallBlockScopeEvidence marks a Rust call that something the adapter
// does not record as a module item may answer: it sits in a `mod` declared
// inside a block, or an enclosing block item, `use`, statement macro,
// parameter or local binding may name its first path segment. No module item
// may answer it.
const RustCallBlockScopeEvidence = "rust:block_scope_item"

// TypeScriptCallLocalBindingEvidence marks a TypeScript or JavaScript call
// whose first name a scope between it and the module binds itself (a
// parameter, a local, a catch parameter, a nested declaration), or which a
// module-level declaration rebinds against an import. No import and no module
// declaration is proven to be its callee.
const TypeScriptCallLocalBindingEvidence = "typescript:local_binding"

// KotlinCallableShadowEvidence marks a call whose simple name is proven to be
// a local callable value or function-typed parameter. It vetoes constructor
// inference without pretending to resolve invoke dispatch.
const KotlinCallableShadowEvidence = "kotlin:callable_shadow"

// KotlinUnprovenLambdaParameterEvidence marks a call spelling bound to a
// lambda parameter whose type is inferred and may be callable. It vetoes
// constructor inference without claiming invoke dispatch or the parameter's
// resolved type.
const KotlinUnprovenLambdaParameterEvidence = "kotlin:lambda_parameter_shadow"

// RustTraitImplVisibility is the visibility recorded for an item of a trait
// impl (`impl Trait for T`). Such an item is as visible as the trait, which
// the parser does not know, so it is neither private nor public.
const RustTraitImplVisibility = "trait_impl"

type ParsedFile struct {
	Language                  string
	Symbols                   []Symbol
	References                []Reference
	Edges                     []Edge
	Imports                   []string
	Scope                     ScopeEvidence
	ReExports                 []ReExport
	FileTokens                map[string]float64
	TestLinks                 []TestLink
	SwiftInheritanceRelations []SwiftInheritanceRelation
	SwiftDeclarationFacts     []SwiftDeclarationFact
	SwiftExtensionMemberships []SwiftExtensionMembership
	KotlinJVMCallableEvidence []KotlinJVMCallableEvidence
	KotlinJVMNameEvidence     []KotlinJVMNameEvidence
	JVMTypeEvidence           []JVMTypeEvidence
}

// JVMTypeEvidence is source syntax only. It never claims a canonical JVM type
// or compiler lowering result.
type JVMTypeEvidence struct {
	SymbolIndex           int
	EvidenceKey           string
	OwnerName             string
	FilePath              string
	SourceLanguage        string
	Kind                  string
	Modifiers             string
	ConstructorVisibility string
	TypeParams            bool
	UnderlyingType        string
	UnderlyingState       string
	AliasTarget           string
	SyntaxState           string
	Provenance            string
	Params                []JVMCallableTypeEvidence
}

// KotlinTypeHierarchyEdgeKind is source-proven inheritance/implementation
// structure. It is never a call edge and must not be used as runtime dispatch.
const KotlinTypeHierarchyEdgeKind = "type_hierarchy"

const KotlinMethodOverrideEdgeKind = "method_override"

type JVMCallableTypeEvidence struct {
	Position    string
	Syntax      string
	SyntaxState string
}

// KotlinJVMCallableEvidence describes Java-visible value-parameter arities
// without manufacturing symbols for compiler-generated overloads.
type KotlinJVMCallableEvidence struct {
	SymbolIndex int
	Known       bool
	ArityMin    int
	ArityMax    int
}

// KotlinJVMNameEvidence records a declaration-level @JvmName on a Kotlin
// function. Known carries the exact JVM method name; an unknown fact means a
// rename exists whose name the parser cannot prove, so the source name is
// retired without a replacement. Functions without @JvmName have no fact.
type KotlinJVMNameEvidence struct {
	SymbolIndex int
	Known       bool
	JVMName     string
}

type SwiftInheritanceRelation struct {
	Child       string
	Target      string
	Relation    string
	Range       Position
	Generic     bool
	Constrained bool
}

type SwiftDeclarationFact struct {
	SymbolIndex int
	Final       bool
	Override    bool
	Dispatch    string
}

type SwiftExtensionMembership struct {
	SymbolIndex int
	Target      string
	Range       Position
	Generic     bool
	Constrained bool
}

// ScopeEvidence contains syntax-proven facts used by later language-specific
// resolvers. It deliberately contains no destination identity.
type ScopeEvidence struct {
	Package              string
	ModulePath           string
	Imports              []ScopeImport
	Modules              []RustModule
	RustValueItems       []RustValueItem
	GoLocals             []GoLocalBinding
	GoFunctionResults    []GoFunctionResult
	GoFile               *GoFileIdentity
	SwiftLexicalBindings []SwiftLexicalBinding
	JVMFacade            JVMFileFacade
	// TerraformComplete reports that the HCL adapter parsed this Terraform
	// file without a syntax error, so every declaration it holds is recorded.
	// It is persisted as the file's file_scope_evidence row; a Terraform file
	// without one (a parse error, a failed or oversize parse, the non-cgo
	// fallback) proves nothing about its directory.
	TerraformComplete bool
	// LuaDebugFree reports that the Lua adapter proved this file's code
	// cannot reach the debug library. It is persisted as the file's
	// file_scope_evidence row; a Lua file without one may rewrite the locals
	// and upvalues of any other file, so no Lua lexical binding in the
	// repository is proven while it is indexed.
	LuaDebugFree bool
}

// GoFileIdentity is what a Go file's own header says about the package it
// joins; a Go file whose header did not parse has none. BuildConstraint is the //go:build (or combined // +build) expression
// in canonical form, empty when there is none.
type GoFileIdentity struct {
	Package         string
	BuildConstraint string
}

// JVMFileFacade is the JVM class a Kotlin source file compiles its top-level
// declarations into. Class is the simple name (the package is Package); it is
// empty when the file has no top-level callable or the parser could not prove
// the name. Explicit reports a proven @file:JvmName, Multifile a proven
// @file:JvmMultifileClass. The facade is a source fact, never a symbol.
type JVMFileFacade struct {
	Class     string
	Explicit  bool
	Multifile bool
}

// SwiftLexicalBinding is conservative, range-bearing negative evidence for a
// Swift spelling. It identifies a lexical binding but deliberately carries no
// destination identity; consumers use it to refuse an inferred nominal claim.
type SwiftLexicalBinding struct {
	Name           string
	Kind           string
	OwnerModule    string
	ScopeStartLine int
	ScopeEndLine   int
}

const (
	SwiftLexicalValue            = "value"
	SwiftLexicalParameter        = "parameter"
	SwiftLexicalLocalFunction    = "local_function"
	SwiftLexicalTypealias        = "typealias"
	SwiftLexicalLocalNominal     = "local_nominal"
	SwiftLexicalGenericParameter = "generic_parameter"
)

// GoLocalBinding is one syntax-proven Go lexical binding: a name that some
// block in the file binds itself, over the line range that block spans.
//
// It exists to answer two separate questions, and conflating them is the bug it
// was written for. The first is whether a selector qualifier is local at all --
// `Name` plus the range answers that, and a local qualifier can never be an
// imported package no matter what the file's import aliases say. The second is
// what that local's type is, which the type fields answer only when the syntax
// states it outright. A binding with an empty TypeName is still a complete
// answer to the first question, and no answer at all to the second: it vetoes,
// and it binds nothing.
//
// A receiver, parameter, named result, range or type-switch variable covers
// its whole construct. A `var`, `const` or `:=` binding covers its block from
// the line its declaration starts on, so a use above it, which names an outer
// binding, is not claimed by the inner one.
type GoLocalBinding struct {
	Name           string
	ScopeStartLine int
	ScopeEndLine   int

	// TypeName is the bare type name with pointer stars, parentheses and type
	// arguments stripped: `*Store` and `Store[K,V]` both give `Store`. Empty
	// means the syntax did not prove a type.
	TypeName string

	// TypePackage is the qualifier as written in the type expression -- `pkg`
	// in `var x pkg.Type` -- and is empty for a type named without one, which
	// in Go means the file's own package.
	TypePackage string

	// TypeImportPath is TypePackage resolved through the file's import aliases,
	// empty when TypePackage is empty or matches no import.
	TypeImportPath string

	// Pointer records that the proven type was a pointer expression. It is the
	// only method-set input this evidence carries.
	Pointer bool

	// InitFunction names the package-level function whose single result
	// initializes a binding with no spelled type (`s := NewServer()`); the
	// resolver types the binding only through that function's
	// GoFunctionResult. InitImportPath is the import the call was qualified
	// through, empty for the file's own package. A call whose callee or
	// qualifier a local binds records neither.
	//
	// A selector call made directly on such a call (`NewServer().Start()`) is
	// recorded as a binding named `NewServer()` over the inner call's lines,
	// so the edge `NewServer().Start` is owned like any local receiver call.
	InitFunction   string
	InitImportPath string
}

// GoFunctionResult is the single named result type of a non-generic
// package-level Go function. TypeImportPath is empty when the type is named
// without a qualifier, which means the function's own package.
type GoFunctionResult struct {
	Function       string
	TypeName       string
	TypeImportPath string
}

type ScopeImport struct {
	SourceSpecifier string
	ImportedName    string
	LocalName       string
	Kind            string
	Wildcard        bool
	Static          bool
	ReExport        bool
	NamespaceExport bool
	TypeOnly        bool
	OwnerModule     string
}

// RustValueItem is a module-level declaration the parser records no symbol
// for, yet which can answer a bare call: a const, a static or an extern-block
// function or static (Kind RustValueItemDecl, Name spelled), or an item-level
// macro invocation whose expansion is not read and so may declare any item
// (Kind RustValueItemMacro, Name the macro as written). OwnerModule is the
// module whose scope holds it, spelled as the owner of an import.
type RustValueItem struct {
	OwnerModule string
	Name        string
	Kind        string
}

const (
	RustValueItemDecl  = "decl"
	RustValueItemMacro = "macro"
	// RustValueItemUnproven names (by persisted qualified name, or a prefix of
	// it) a declaration an unknown attribute macro may have rewritten or
	// dropped: it binds no call.
	RustValueItemUnproven = "unproven"
)

type RustModule struct {
	Name        string
	OwnerModule string
	// ExternalPath is, for an out-of-line `mod name;`, the candidate source stem
	// relative to the declaring file's directory with '/' as the separator
	// ("name" under lib.rs, main.rs or mod.rs; "<file stem>/name" otherwise).
	// The store joins it with the declaring file's logical repository path and
	// matches "<stem>.rs" or "<stem>/mod.rs" exactly. Empty for inline modules.
	// Inline modules around the declaration are not in the stem: the store
	// inserts one directory per inline module of OwnerModule before the name.
	ExternalPath string
	Inline       bool
	Visibility   string
}

const (
	ScopeImportNamed      = "named"
	ScopeImportDefault    = "default"
	ScopeImportNamespace  = "namespace"
	ScopeImportSideEffect = "side_effect"
	ScopeImportUse        = "use"

	// ScopeImportLocalBinding is negative scope evidence rather than an import:
	// it records that a lexical scope binds a name itself (a parameter, an
	// assignment, a nested declaration), so a resolver can tell that an import
	// of that name does not reach a call site below it. OwnerModule carries the
	// scope, LocalName the bound name, and SourceSpecifier is empty.
	ScopeImportLocalBinding = "local_binding"

	// ScopeImportTypedBinding records a value binding whose declared type is
	// syntax-proven. SourceSpecifier carries the type spelling; OwnerModule
	// carries the exact lexical owner.
	ScopeImportTypedBinding  = "typed_binding"
	ScopeImportPHPTraitScope = "php_trait_scope"

	// ScopeImportDartDeferred is a Dart `deferred as p` import: a namespace
	// row whose library loads only after p.loadLibrary(). ScopeImportDartHide
	// is one name a Dart `hide` combinator removes from an import or export;
	// ImportedName carries it. No resolver reads either yet.
	ScopeImportDartDeferred = "dart_deferred"
	ScopeImportDartHide     = "dart_hide"

	// ScopeImportNestedDeclaration is a local binding a nested `def` or `class`
	// makes in the function that encloses it. It shadows an import of the same
	// name the way any other local does, but the name it binds is a symbol this
	// graph holds, so it is not a reason to refuse every other strategy.
	ScopeImportNestedDeclaration = "nested_decl"

	// ScopeImportClassBodyBinding is a name a Python class body binds itself,
	// owned by the function the class is written in: a call made directly in
	// a class body is attributed to that function. It shadows an import only
	// for calls attributed to that function itself, never for the methods or
	// nested functions under it, which skip the class's scope.
	ScopeImportClassBodyBinding = "class_body_binding"

	// ScopeImportClassHeaderBinding is a name a Python class body binds,
	// owned by one of the class's direct methods: the method's parameter
	// defaults and annotations are evaluated in the class body, but a call in
	// its `def` header is attributed to the method. ImportedName carries the
	// header's last line; the binding shadows an import only for calls
	// attributed to that method on or before that line.
	ScopeImportClassHeaderBinding = "class_header_binding"
	ScopeImportRubyLexicalParent  = "ruby_lexical_parent"

	// ScopeImportRubySingletonVisibility is a syntax-proven visibility override
	// for one singleton method, spelled by literal name: `private_class_method
	// :run` in a class/module body, or `private :run` inside `class << self`.
	// OwnerModule is the semantic owner's qualified name, LocalName the method
	// name, SourceSpecifier one of public/private/protected, Static always
	// true. Ruby reopens classes, so an override may live in a file other than
	// the definition's; a consumer has to read them repo-wide per owner.
	ScopeImportRubySingletonVisibility = "ruby_singleton_visibility"

	// ScopeImportRubySingletonVisibilityUnknown is an owner-level hazard: a
	// visibility or module-singleton operation was recognised but its targets
	// are not literal names (`private_class_method *names`, `module_function`).
	// OwnerModule is the semantic owner; nothing else is asserted. It means the
	// owner's singleton visibility is unknown, not that any method is private.
	ScopeImportRubySingletonVisibilityUnknown = "ruby_singleton_visibility_unknown"

	// ScopeImportRubyConstantVisibility is an explicit constant visibility
	// override. OwnerModule is the semantic owner, LocalName the constant name,
	// SourceSpecifier public or private, and Static is always true. Ruby
	// constants are public by default, so no row means public.
	ScopeImportRubyConstantVisibility = "ruby_constant_visibility"

	// ScopeImportRubyConstantVisibilityUnknown withdraws visibility for every
	// constant under OwnerModule when a recognised mutator has dynamic targets.
	ScopeImportRubyConstantVisibilityUnknown = "ruby_constant_visibility_unknown"

	// ScopeImportRubyConstantIdentityUnknown says a constant's identity was
	// reassigned in a lexical owner this parser proved: `Service = Other`,
	// `const_set(:Service, X)`, `remove_const(:Service)`, `autoload :Lazy, ...`.
	// A `class`/`module` declaration is then no longer evidence that the
	// constant still denotes that declaration -- `App::Service.run` calls
	// `Other.run` -- so the constant identity is unprovable. OwnerModule is the
	// exact semantic constant qname whose identity moved, LocalName its last
	// segment. No destination identity is asserted.
	ScopeImportRubyConstantIdentityUnknown = "ruby_constant_identity_unknown"

	// ScopeImportSwiftMemberValue records a type-owned Swift property value.
	// It is negative evidence for a future method resolver, not a destination.
	ScopeImportSwiftMemberValue = "swift_member_value"
	ScopeImportSwiftEnumCase    = "swift_enum_case"
)

type ReExport struct {
	Source       string
	Name         string
	ExportedName string
	Wildcard     bool
}

type TestLink struct {
	TestName        string
	TargetName      string
	Reason          string
	Score           float64
	TestSymbolKey   string
	TargetStableKey string
	// TestSymbolIndex is an ephemeral reference to the exact symbol in the
	// ParsedFile that emitted this link. It is consumed while persisting the
	// file and is never a durable or public identity.
	TestSymbolIndex *int `json:"-"`
}

type Stats struct {
	RepoRoot      string         `json:"repo_root"`
	RepoID        int64          `json:"repo_id"`
	Files         int64          `json:"files"`
	Symbols       int64          `json:"symbols"`
	References    int64          `json:"references"`
	Edges         int64          `json:"edges"`
	DirtyFiles    int64          `json:"dirty_files"`
	LastScanID    int64          `json:"last_scan_id"`
	LastIndexedAt string         `json:"last_indexed_at,omitempty"`
	Languages     map[string]int `json:"languages"`
	// Freshness is set only by graph_stats and the stats command; other
	// callers that embed Stats leave it nil and the key absent.
	Freshness *Freshness `json:"freshness,omitempty"`
}

// Freshness states. None of them means "fresh": codegraph cannot prove the
// graph matches the working tree without rescanning it.
const (
	FreshnessKnownStale       = "known_stale"
	FreshnessNoKnownStaleness = "no_known_staleness"
	FreshnessUnknown          = "unknown"
)

// Freshness verdicts, in the order they are decided. None claims the working
// tree matches the graph: consistent_with_last_scan means only that no stored
// fact and no live writer contradicts the last completed scan.
const (
	FreshnessVerdictIndexIncomplete        = "index_incomplete"
	FreshnessVerdictWriterActive           = "writer_active"
	FreshnessVerdictAbandonedScan          = "abandoned_scan"
	FreshnessVerdictLivenessUnknown        = "liveness_unknown"
	FreshnessVerdictStaleKnown             = "stale_known"
	FreshnessVerdictConsistentWithLastScan = "consistent_with_last_scan"
)

// Freshness is a read-only account of what the stored graph can say about its
// own staleness. Every field has an explicit unknown; nothing claims "fresh".
//
// State is unknown when no scan ever completed and no other reason fires,
// known_stale when any reason other than never_completed fires, and
// no_known_staleness otherwise. State and Reasons look only at the latest
// scan, so a later completed path-scoped update or watch flush clears
// latest_scan_failed even when an earlier failed full update left its work
// undone; Coverage is where whole-repository evidence lives.
type Freshness struct {
	State   string   `json:"state"`
	Reasons []string `json:"reasons"`
	// Verdict is one FreshnessVerdict* value; see docs/freshness.md.
	Verdict           string                `json:"verdict"`
	LastCompletedScan *FreshnessScan        `json:"last_completed_scan"`
	LatestScan        *FreshnessScan        `json:"latest_scan"`
	RunningScans      FreshnessRunningScans `json:"running_scans"`
	DirtyQueue        FreshnessDirtyQueue   `json:"dirty_queue"`
	// Watcher is "not_in_this_process": the processes that answer graph_stats
	// and stats never run a watcher, and no watcher liveness is persisted.
	Watcher string `json:"watcher"`
	// LiveWatcher is what OS locks on this host prove about a watcher of this
	// repository in any process: "watching", "unverified" (starting up or
	// recovering), "none", or "unknown" when a lock could not be probed. A
	// watcher on another host reads "none".
	LiveWatcher string            `json:"live_watcher"`
	Worktree    FreshnessWorktree `json:"worktree"`
	Filesystem  string            `json:"filesystem"`
	Coverage    FreshnessCoverage `json:"coverage"`
	// ResolverPolicyPending lists languages whose edges an older resolver
	// policy decided; nil when it cannot be read (see ResolverPolicy).
	ResolverPolicyPending []string `json:"resolver_policy_pending"`
	// ResolverPolicy is "converged", "pending" or "unknown".
	ResolverPolicy string `json:"resolver_policy"`
	// ParserProfileUnconverged lists languages whose files carry more than
	// one parser profile, or none recorded; nil when it cannot be read.
	ParserProfileUnconverged []string `json:"parser_profile_unconverged"`
	// ParserProfile is "converged", "unconverged" or "unknown". It compares
	// the stored files with each other, not with this binary's parsers.
	ParserProfile string `json:"parser_profile"`
	// ParserProfileCompatibility compares the stored profiles with the
	// parsers of the binary reading them.
	ParserProfileCompatibility FreshnessParserCompatibility `json:"parser_profile_compatibility"`
	// LiveChangedSinceSnapshot is true when the freshness was read from a
	// snapshot and the database it was taken from may have changed since.
	LiveChangedSinceSnapshot bool `json:"-"`
}

// FreshnessParserCompatibility is "current" when every stored profile is this
// binary's, "obsolete" when some language holds an older version of this
// binary's parser (the next scan reparses it), and "unknown" otherwise. Reason
// explains State; Languages lists every language that is not current.
type FreshnessParserCompatibility struct {
	State     string                    `json:"state"`
	Reason    string                    `json:"reason"`
	Languages []FreshnessParserLanguage `json:"languages"`
}

type FreshnessParserLanguage struct {
	Language string `json:"language"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	// Stored lists the distinct stored profiles; "unknown" for files indexed
	// before provenance was recorded.
	Stored  []string `json:"stored_profiles"`
	Current string   `json:"current_profile,omitempty"`
}

// FreshnessCoverage is the recorded evidence of whole-repository coverage. It
// proves which scan last walked the whole repository and at which HEAD; it
// never proves the working tree still matches, since uncommitted edits and
// watcher events that were never queued are not checked.
type FreshnessCoverage struct {
	// Recorded is false when the database predates scan scope recording (a
	// read-only handle does not migrate); every other field is then empty.
	Recorded bool `json:"recorded"`
	// LastFullScan is the newest completed scan whose recorded scope is full.
	// Rows written before scope recording never qualify.
	LastFullScan *FreshnessScan `json:"last_full_scan"`
	// FailedAfterLastFull counts failed scans of any scope that started after
	// LastFullScan or closed no earlier than it started (every failed scan
	// when there is none): each ran while or after the full scan read the
	// tree and may have left partial writes no full scan has covered since.
	// Times have one-second resolution, so a failure closing in the second
	// the full scan started counts too.
	FailedAfterLastFull int64 `json:"failed_after_last_full"`
}

type FreshnessScan struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	// Scope is the recorded scope: "full", "paths" or "filtered". A row
	// written before scope recording reads "full" for watch_config, a kind
	// that never takes paths, and "unknown" otherwise.
	Scope     string `json:"scope"`
	ErrorText string `json:"error_text,omitempty"`
	// HeadAtStart and HeadAtFinish are HEAD read before the scan began and
	// before it was recorded completed; absent when not read or not recorded.
	HeadAtStart  string `json:"head_at_start,omitempty"`
	HeadAtFinish string `json:"head_at_finish,omitempty"`
	// Overlap is "none" when no other scan of this repository was running at
	// any point while this one ran, "yes" when one was (or a crashed scan's
	// row still reads running), and "unknown" when not recorded.
	Overlap string `json:"overlap"`
}

type FreshnessRunningScans struct {
	Count int64 `json:"count"`
	// AfterLastCompleted counts running rows newer than the last completed
	// scan; older ones were superseded.
	AfterLastCompleted int64 `json:"after_last_completed"`
	// Liveness comes from a non-blocking probe of the shared scan lock:
	// "active" when the lock is held and no other repository in the database
	// has running rows (a scan takes the lock before inserting its row);
	// "abandoned" when rows read running while the probe held the lock
	// exclusively, so no lock-aware process holds it (a scan by a binary older
	// than the lock is not seen; run recover-scans); "none" when the lock is
	// free and nothing runs; "unknown" when there is no lock file, it cannot
	// be probed, or it is held beside another repository's running rows.
	Liveness string `json:"liveness"`
}

type FreshnessDirtyQueue struct {
	Queued   int64 `json:"queued"`
	InFlight int64 `json:"in_flight"`
	// OldestQueuedAt covers queued rows only; claiming a row rewrites its time.
	OldestQueuedAt string `json:"oldest_queued_at,omitempty"`
}

type FreshnessWorktree struct {
	RepoRoot      string `json:"repo_root"`
	CanonicalPath string `json:"canonical_path"`
	// HeadAtIndex is HEAD at the finish of the last completed full scan
	// (source "last_full_scan"). Without such a scan that recorded its HEAD,
	// it is git_history_state.watermark_sha (source "git_history_watermark"):
	// HEAD as probed by the most recent scan that reached its history phase,
	// which may have failed afterwards or been path-scoped. "unknown" (source
	// "none") when neither is recorded.
	HeadAtIndex       string `json:"head_at_index"`
	HeadAtIndexSource string `json:"head_at_index_source"`
	HeadNow           string `json:"head_now"`
	// HeadChanged is "yes", "no" or "unknown" (unknown unless both heads are).
	HeadChanged string `json:"head_changed"`
}

type TaskContext struct {
	Task      string            `json:"task"`
	Files     []TaskContextFile `json:"files"`
	TestFiles []TaskContextFile `json:"test_files,omitempty"`

	// EstimatedTokens is the estimated size of this response, measured on the
	// serialized document itself. It is an estimate (bytes/4), not a model
	// provider's token count.
	EstimatedTokens int `json:"estimated_tokens"`
	// MaxTokens is the budget this page was selected to fit.
	MaxTokens int `json:"max_tokens"`
	// HasMore reports that ranked context was withheld to fit the budget.
	HasMore bool `json:"has_more"`
	// NextCursor is an opaque continuation token, present only when HasMore.
	NextCursor string `json:"next_cursor,omitempty"`
	// ReturnedSymbols and RemainingSymbols count symbol records on this page and
	// still withheld after it.
	ReturnedSymbols  int `json:"returned_symbols"`
	RemainingSymbols int `json:"remaining_symbols"`
}

type TaskContextFile struct {
	Path           string              `json:"path"`
	Language       string              `json:"language"`
	RelevanceScore float64             `json:"relevance_score"`
	Symbols        []TaskContextSymbol `json:"symbols"`
}

type TaskContextSymbol struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Signature     string `json:"signature,omitempty"`
	DocSummary    string `json:"doc_summary,omitempty"`
	Relevance     string `json:"relevance"` // "direct_match", "caller", "callee", "test"
	QualifiedName string `json:"qualified_name"`

	// SymbolID is the exact drill-down identity: pass it to
	// find_symbol/find_callers/find_callees to fetch this symbol at a higher
	// detail level. StableKey is semantic metadata and may collide; it is not a
	// general exact selector. context_for_task itself never carries source.
	SymbolID  int64  `json:"symbol_id,omitempty"`
	StableKey string `json:"stable_key,omitempty"`
}
