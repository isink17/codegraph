package store

import (
	"strconv"
	"strings"
)

// Explainable edge resolution (P4).
//
// P2 decided which candidates a strategy may consider (language gate,
// resolver_language.go). P3 decided what happens when several survive (refuse to
// guess, resolver_ambiguity.go). P4 answers a third, purely descriptive
// question: once an edge *is* bound, what evidence bound it, and how strong was
// that evidence.
//
// P4 changes nothing about candidate selection. Every strategy matches the same
// columns with the same predicates, under the same gates, and binds exactly the
// edges it bound before. The only difference is that a bind now also persists
// two columns describing itself (migration 019). An edge that was unresolved
// stays unresolved and carries no metadata; an edge that was resolved stays
// resolved and gains an explanation.
//
// Two rules keep this honest:
//
//  1. Provenance is the strategy that actually performed the bind, never a
//     reconstruction. Several strategies can reach the same destination, so a
//     value inferred after the fact from graph shape would be a guess. Rows
//     written before migration 019 therefore keep '' (unknown) rather than a
//     backfilled value.
//  2. Confidence is a function of the strategy alone -- see
//     resolutionConfidenceFor. It is not influenced by language, repository
//     size, symbol popularity, or how many edges a name attracted. Two edges
//     bound by the same strategy always report the same confidence.

// Resolution strategy values. These are persisted in
// `edges.resolution_strategy` and surface in export/MCP payloads, so they are a
// stable contract: rename with a migration, not in place.
const (
	// ResolutionStrategyExactQualified: the edge's dst_name equalled a symbol's
	// full `qualified_name`, and exactly one same-language symbol claimed it.
	// (ResolveEdges Strategy 1; the qualified branch of the Go-side binder.)
	ResolutionStrategyExactQualified = "exact_qualified"

	// ResolutionStrategyExactName: the edge's dst_name equalled a symbol's bare
	// `name`, restricted to callable/type kinds (resolverBareNameKindsSQL), and
	// exactly one same-language symbol claimed it. (ResolveEdges Strategy 2.)
	ResolutionStrategyExactName = "exact_name"

	// ResolutionStrategyReceiverMethod: the edge's dst_name equalled the bare
	// `name` of exactly one same-language symbol that has a container
	// (a method on some receiver). The call site itself carried no receiver
	// evidence -- the container came from the destination.
	// (ResolveEdges Strategy 4.)
	ResolutionStrategyReceiverMethod = "receiver_method"

	// ResolutionStrategySlashSuffix: the edge's dst_name equalled the persisted
	// `symbols.qualified_suffix` (the part of qualified_name after the last '/')
	// of exactly one same-language symbol. (ResolveEdges Strategy 3a.)
	ResolutionStrategySlashSuffix = "slash_suffix"

	// ResolutionStrategyDotTail2: the edge's dst_name (exactly one dot, no
	// slash) equalled the persisted `symbols.dot_tail2` -- the last two
	// dot-separated segments of the destination's after-slash name -- for
	// exactly one same-language symbol. (ResolveEdges Strategy 3b.)
	ResolutionStrategyDotTail2 = "dot_tail2"

	// ResolutionStrategyDotTail3: the edge's dst_name (exactly two dots, no
	// slash) equalled the persisted `symbols.dot_tail3` for exactly one
	// same-language symbol. Schema-backed prelude of Strategy 3c, and stricter
	// than the LIKE it stands in for.
	ResolutionStrategyDotTail3 = "dot_tail3"

	// ResolutionStrategyDotSuffix: the edge's dst_name matched
	// `qualified_name LIKE '%.' || dst_name` for exactly one same-language
	// symbol. This is the loosest predicate the resolver owns: SQLite's LIKE is
	// ASCII case-insensitive and treats '_' and '%' inside dst_name as
	// wildcards. (ResolveEdges Strategy 3c fallback.)
	ResolutionStrategyDotSuffix = "dot_suffix"

	// ResolutionStrategyBareTail: RETIRED by P22.8; no resolver produces it any
	// more. The constant survives because old databases still carry the label
	// and migration 027 has to name it.
	//
	// It was the Go-side binder's weakest fallback, on the path-scoped and
	// name-targeted entrypoints only: a bare dst_name -- or, for import-path
	// spellings containing '/', its last dot-separated segment -- equalled the
	// bare `name` of exactly one same-language symbol, with no symbol-kind
	// restriction.
	//
	// Both halves of that were wrong once P22.5 landed. The slash half degraded
	// `database/sql.Open` to `Open` and bound the project's own unique `Open`,
	// which no import evidence ever named; own-module import paths are resolved
	// by module_import from real evidence and everything else points outside the
	// repository (binderFallback). The bare half differed from the repo-wide
	// bare-name strategy only by dropping its kind restriction, which made the
	// two pipelines disagree about whether a name was ambiguous -- so the binder
	// now applies the same restriction and reports the same strategy.
	ResolutionStrategyBareTail = "bare_tail"

	// ResolutionStrategyCrossLanguageSharedName: a cross_language_ref edge whose
	// source file imports the destination's file across a language boundary, and
	// whose source symbol shares its bare name with exactly one symbol in that
	// imported file. The import bridge is the evidence; the shared name only
	// picks which symbol inside the bridged file. A shared name without a bridge
	// is coincidence and links nothing. See cross_language_links.go.
	ResolutionStrategyCrossLanguageSharedName = "cross_language_shared_name"

	// ResolutionStrategyCrossLanguageImportPath: the same import bridge, where
	// no name corresponds and the imported file holds exactly one link-eligible
	// symbol, so the bridge alone leaves one candidate. Two candidates abstain.
	//
	// Neither strategy is asserted by a call site, which is why both sit in the
	// lowest confidence tier.
	ResolutionStrategyCrossLanguageImportPath = "cross_language_import_path"

	// ResolutionStrategyModuleImport binds a Go package-qualified edge after
	// the source file import, declared module, and exact package directory agree.
	ResolutionStrategyModuleImport = "module_import"

	// ResolutionStrategyGoPackageScope: the edge is a bare call in a Go file and
	// the destination is the sole package-level declaration of that name in the
	// calling symbol's own Go package -- the only thing a bare Go identifier can
	// name (P22.6, go_package_scope.go). It is a distinct strategy rather than a
	// narrowed exact_name because its candidate set is a package, not the
	// repository: a name that is ambiguous repo-wide can still be unambiguous
	// here, and a name that is unique repo-wide reaches nothing from outside its
	// package.
	ResolutionStrategyGoPackageScope = "go_package_scope"

	// ResolutionStrategyGoReceiverScope: the edge is a Go selector call
	// `x.Method()` whose qualifier `x` the calling file's own lexical scope
	// binds, whose type that binding's syntax states outright, whose Go package
	// is proven (the caller's own, or an import path that maps to one directory
	// of this repository), and which leaves exactly one method of that name on
	// that type. See go_receiver_scope.go.
	//
	// A local qualifier whose type the syntax does not state resolves to
	// nothing at all: the same evidence that proves `x` is local also proves it
	// is not the imported package it is spelled like, so the edge is withheld
	// from every generic strategy rather than handed down to one.
	ResolutionStrategyGoReceiverScope = "go_receiver_scope"

	ResolutionStrategyRustModuleScope        = "rust_module_scope"
	ResolutionStrategyRustUseScope           = "rust_use_scope"
	ResolutionStrategyRustAssociatedFunction = "rust_associated_function"
	ResolutionStrategyJavaPackageScope       = "java_package_scope"
	ResolutionStrategyJavaImportScope        = "java_import_scope"
	ResolutionStrategyJavaStaticImport       = "java_static_import"
	ResolutionStrategyJavaConstructor        = "java_constructor"

	// ResolutionStrategyJavaReceiverScope: the edge is a Java call `x.m(...)`
	// whose receiver x is a local, parameter or own-class field whose
	// declaration states its class type, and that class is the one visible project class of that
	// name and declares exactly one method of that name the argument count
	// admits. See javaReceiverMember in java_scope.go.
	ResolutionStrategyJavaReceiverScope = "java_receiver_scope"

	ResolutionStrategyKotlinPackageScope    = "kotlin_package_scope"
	ResolutionStrategyKotlinImportScope     = "kotlin_import_scope"
	ResolutionStrategyKotlinTypeHierarchy   = "kotlin_type_hierarchy"
	ResolutionStrategyKotlinMethodOverride  = "kotlin_method_override"
	ResolutionStrategyTypeScriptModuleScope = "typescript_module_scope"

	// ResolutionStrategyPythonImportScope: the call's leading name is bound by
	// an import statement in the calling Python file, that import names exactly
	// one repository module file, and that file declares exactly one top-level
	// symbol under the requested name. See python_scope.go.
	ResolutionStrategyPythonImportScope = "python_import_scope"

	// ResolutionStrategyPythonModuleScope: the call is a bare name that the
	// calling Python file itself declares exactly once at module level, and no
	// import in that file binds the name.
	ResolutionStrategyPythonModuleScope     = "python_module_scope"
	ResolutionStrategyPythonLocalClassScope = "python_local_class_scope"
	ResolutionStrategyCSharpSameType        = "csharp_same_type"
	ResolutionStrategyCSharpThisScope       = "csharp_this_scope"
	ResolutionStrategyCSharpTypeScope       = "csharp_type_scope"
	ResolutionStrategyCSharpAliasScope      = "csharp_alias_scope"
	ResolutionStrategyCSharpStaticUsing     = "csharp_static_using"
	ResolutionStrategyCSharpTypedReceiver   = "csharp_typed_receiver"

	// PHP scoped static calls (P22.44, php_scope.go). The type is proven by one
	// syntactic evidence level, the method is the unique syntax-proven static
	// member of that exact type the caller may see, and the source namespace
	// comes from the calling symbol -- so nothing about either identity is
	// guessed.
	//
	//	php_type_scope    absolute `\A\B::m`, `namespace\B::m`, or the caller's
	//	                  own namespace + relative spelling
	//	php_alias_static  a `use` (php_type) import owns the first segment
	//	php_self_static   `self::m` inside a type
	ResolutionStrategyPHPTypeScope     = "php_type_scope"
	ResolutionStrategyPHPAliasStatic   = "php_alias_static"
	ResolutionStrategyPHPSelfStatic    = "php_self_static"
	ResolutionStrategyPHPThisInstance  = "php_this_instance"
	ResolutionStrategyPHPTypedProperty = "php_typed_property"
	ResolutionStrategyPHPComposerPSR4  = "php_composer_psr4"
	ResolutionStrategyRubyImplicitSelf = "ruby_implicit_self"
	ResolutionStrategyRubyExplicitSelf = "ruby_explicit_self"
	// lua_local_function: a bare Lua call the parser bound, by lexical scope,
	// to one never-reassigned `local function` statement of the same file.
	ResolutionStrategyLuaLocalFunction = "lua_local_function"
	// scala_local_function: a bare Scala call the parser bound, by lexical
	// scope, to one local def of the same file with no other spelling of its
	// name in the declaring scope.
	ResolutionStrategyScalaLocalFunction = "scala_local_function"
	// dart_lexical_function: a bare Dart call the parser bound, by lexical
	// scope, to one local or top-level function of the same file.
	ResolutionStrategyDartLexicalFunction = "dart_lexical_function"
	// terraform_module_scope: a Terraform reference whose static address is
	// declared exactly once in the referring file's directory (its module),
	// in a directory with no unparsed Terraform file.
	ResolutionStrategyTerraformModuleScope = "terraform_module_scope"

	// ruby_lexical_constant: `Service.run` / `Service::run` where `Service` is
	// exactly one constant token, the caller's own file proves the lexical
	// nesting its definition sits in, the first nesting level that owns that
	// constant name is the target's semantic owner, and the owner has exactly
	// one public singleton method of that name.
	ResolutionStrategyRubyLexicalConstant                                        = "ruby_lexical_constant"
	ResolutionStrategyRubyConstantPath                                           = "ruby_constant_path"
	ResolutionStrategySwiftSelfScope                                             = "swift_self_scope"
	ResolutionStrategySwiftSelfTypeScope                                         = "swift_self_type_scope"
	ResolutionStrategySwiftClassSelfFinalScope                                   = "swift_class_self_final_scope"
	ResolutionStrategySwiftClassSelfTypeFinalScope                               = "swift_class_self_type_final_scope"
	ResolutionStrategySwiftClassSelfFinalMethodScope                             = "swift_class_self_final_method_scope"
	ResolutionStrategySwiftClassSelfStaticMethodScope                            = "swift_class_self_static_method_scope"
	ResolutionStrategySwiftClassSelfFinalClassMethodScope                        = "swift_class_self_final_class_method_scope"
	ResolutionStrategySwiftClassSelfTypeStaticMethodScope                        = "swift_class_self_type_static_method_scope"
	ResolutionStrategySwiftClassSelfTypeFinalClassMethodScope                    = "swift_class_self_type_final_class_method_scope"
	ResolutionStrategySwiftClassSelfInheritedFinalMethodScope                    = "swift_class_self_inherited_final_method_scope"
	ResolutionStrategySwiftClassSelfMultilevelInheritedFinalMethodScope          = "swift_class_self_multilevel_inherited_final_method_scope"
	ResolutionStrategySwiftClassSelfTypeInheritedStaticMethodScope               = "swift_class_self_type_inherited_static_method_scope"
	ResolutionStrategySwiftClassSelfTypeMultilevelInheritedStaticMethodScope     = "swift_class_self_type_multilevel_inherited_static_method_scope"
	ResolutionStrategySwiftClassSelfTypeMultilevelInheritedFinalClassMethodScope = "swift_class_self_type_multilevel_inherited_final_class_method_scope"
	ResolutionStrategySwiftClassSelfTypeInheritedFinalClassMethodScope           = "swift_class_self_type_inherited_final_class_method_scope"
	ResolutionStrategySwiftInitializerScope                                      = "swift_initializer_scope"
	ResolutionStrategySwiftSuperScope                                            = "swift_super_scope"
	ResolutionStrategySwiftSuperMultilevelInheritedMethodScope                   = "swift_super_multilevel_inherited_method_scope"
	ResolutionStrategySwiftSuperTypeScope                                        = "swift_super_type_scope"
	ResolutionStrategySwiftSuperMultilevelTypeScope                              = "swift_super_multilevel_type_scope"
	ResolutionStrategySwiftSuperExtensionScope                                   = "swift_super_extension_scope"
	ResolutionStrategySwiftSuperExtensionMultilevelInheritedMethodScope          = "swift_super_extension_multilevel_inherited_method_scope"
	ResolutionStrategySwiftSuperExtensionTypeScope                               = "swift_super_extension_type_scope"
	ResolutionStrategySwiftSuperExtensionMultilevelTypeScope                     = "swift_super_extension_multilevel_type_scope"
)

// Resolution confidence tiers, persisted in `edges.resolution_confidence`.
//
// Three coarse tiers, not a score. The resolver has no calibrated probability
// to report and inventing one (0.87) would read as measured when it is not.
// What it does have is a partial order over the *kind* of evidence a bind used,
// and that is exactly what these tiers encode:
//
//	high    The edge's dst_name was matched in full against a symbol identity
//	        column (`qualified_name` or `name`) that the destination genuinely
//	        owns, uniquely within the calling language. Nothing about the name
//	        was discarded to make the match.
//
//	medium  The match required either truncating the destination's identity to
//	        a suffix/tail (slash_suffix, dot_tail2, dot_tail3) or
//	        accepting an owner the call site never named (receiver_method). Still
//	        a unique same-language candidate under an exact equality predicate,
//	        but part of the identity was dropped to reach it.
//
//	low     The match came from a fuzzy or non-call predicate: the LIKE-based
//	        dot_suffix fallback (case-insensitive, wildcard-permeable), or a
//	        cross-language link derived from a file-level import bridge rather
//	        than from any call site.
//
// No tier means "wrong": every bind still had to be the unique language-compatible
// candidate at its strategy's evidence level. The tier says how much of the
// destination's identity the evidence actually pinned down.
const (
	ResolutionConfidenceHigh   = "high"
	ResolutionConfidenceMedium = "medium"
	ResolutionConfidenceLow    = "low"
)

// resolutionConfidenceByStrategy is the single mapping. Every strategy constant
// above must appear here; resolutionConfidenceFor panics on an unregistered
// value so a new strategy cannot ship without a deliberate confidence decision.
var resolutionConfidenceByStrategy = map[string]string{
	ResolutionStrategyExactQualified: ResolutionConfidenceHigh,
	ResolutionStrategyExactName:      ResolutionConfidenceHigh,

	ResolutionStrategyReceiverMethod: ResolutionConfidenceMedium,
	ResolutionStrategySlashSuffix:    ResolutionConfidenceMedium,
	ResolutionStrategyDotTail2:       ResolutionConfidenceMedium,
	ResolutionStrategyDotTail3:       ResolutionConfidenceMedium,
	ResolutionStrategyBareTail:       ResolutionConfidenceMedium,

	ResolutionStrategyDotSuffix:               ResolutionConfidenceLow,
	ResolutionStrategyCrossLanguageSharedName: ResolutionConfidenceLow,
	ResolutionStrategyCrossLanguageImportPath: ResolutionConfidenceLow,
	ResolutionStrategyModuleImport:            ResolutionConfidenceHigh,

	// The name is matched in full against `symbols.name`, and the destination's
	// package is proven rather than assumed, so nothing about either identity is
	// discarded to reach the match.
	ResolutionStrategyGoPackageScope: ResolutionConfidenceHigh,

	// The method name is matched in full against `symbols.name`, its owner in
	// full against `symbols.container_name`, and the package is proven rather
	// than assumed. Nothing about the destination's identity is discarded, and
	// the receiver's type is read off the syntax rather than inferred.
	ResolutionStrategyGoReceiverScope: ResolutionConfidenceHigh,

	ResolutionStrategyRustModuleScope:        ResolutionConfidenceHigh,
	ResolutionStrategyRustUseScope:           ResolutionConfidenceHigh,
	ResolutionStrategyRustAssociatedFunction: ResolutionConfidenceHigh,
	ResolutionStrategyJavaPackageScope:       ResolutionConfidenceHigh,
	ResolutionStrategyJavaImportScope:        ResolutionConfidenceHigh,
	ResolutionStrategyJavaStaticImport:       ResolutionConfidenceHigh,
	ResolutionStrategyJavaConstructor:        ResolutionConfidenceHigh,
	ResolutionStrategyJavaReceiverScope:      ResolutionConfidenceHigh,
	ResolutionStrategyKotlinPackageScope:     ResolutionConfidenceHigh,
	ResolutionStrategyKotlinImportScope:      ResolutionConfidenceHigh,
	ResolutionStrategyKotlinTypeHierarchy:    ResolutionConfidenceHigh,
	ResolutionStrategyKotlinMethodOverride:   ResolutionConfidenceHigh,
	ResolutionStrategyTypeScriptModuleScope:  ResolutionConfidenceHigh,

	// Both Python strategies match the name in full against `symbols.name` in a
	// file the import syntax (or the module itself) proves, so nothing about
	// either identity is discarded to reach the match.
	ResolutionStrategyPythonImportScope:                                          ResolutionConfidenceHigh,
	ResolutionStrategyPythonModuleScope:                                          ResolutionConfidenceHigh,
	ResolutionStrategyPythonLocalClassScope:                                      ResolutionConfidenceHigh,
	ResolutionStrategyCSharpSameType:                                             ResolutionConfidenceHigh,
	ResolutionStrategyCSharpThisScope:                                            ResolutionConfidenceHigh,
	ResolutionStrategyCSharpTypeScope:                                            ResolutionConfidenceHigh,
	ResolutionStrategyCSharpAliasScope:                                           ResolutionConfidenceHigh,
	ResolutionStrategyCSharpStaticUsing:                                          ResolutionConfidenceHigh,
	ResolutionStrategyCSharpTypedReceiver:                                        ResolutionConfidenceHigh,
	ResolutionStrategyPHPTypeScope:                                               ResolutionConfidenceHigh,
	ResolutionStrategyPHPAliasStatic:                                             ResolutionConfidenceHigh,
	ResolutionStrategyPHPSelfStatic:                                              ResolutionConfidenceHigh,
	ResolutionStrategyPHPThisInstance:                                            ResolutionConfidenceHigh,
	ResolutionStrategyPHPTypedProperty:                                           ResolutionConfidenceHigh,
	ResolutionStrategyPHPComposerPSR4:                                            ResolutionConfidenceHigh,
	ResolutionStrategyRubyImplicitSelf:                                           ResolutionConfidenceHigh,
	ResolutionStrategyRubyExplicitSelf:                                           ResolutionConfidenceHigh,
	ResolutionStrategyLuaLocalFunction:                                           ResolutionConfidenceHigh,
	ResolutionStrategyScalaLocalFunction:                                         ResolutionConfidenceHigh,
	ResolutionStrategyDartLexicalFunction:                                        ResolutionConfidenceHigh,
	ResolutionStrategyTerraformModuleScope:                                       ResolutionConfidenceHigh,
	ResolutionStrategyRubyLexicalConstant:                                        ResolutionConfidenceHigh,
	ResolutionStrategyRubyConstantPath:                                           ResolutionConfidenceHigh,
	ResolutionStrategySwiftSelfScope:                                             ResolutionConfidenceHigh,
	ResolutionStrategySwiftSelfTypeScope:                                         ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfFinalScope:                                   ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeFinalScope:                               ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfFinalMethodScope:                             ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfStaticMethodScope:                            ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfFinalClassMethodScope:                        ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeStaticMethodScope:                        ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeFinalClassMethodScope:                    ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfInheritedFinalMethodScope:                    ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfMultilevelInheritedFinalMethodScope:          ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeInheritedStaticMethodScope:               ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeMultilevelInheritedStaticMethodScope:     ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeMultilevelInheritedFinalClassMethodScope: ResolutionConfidenceHigh,
	ResolutionStrategySwiftClassSelfTypeInheritedFinalClassMethodScope:           ResolutionConfidenceHigh,
	ResolutionStrategySwiftInitializerScope:                                      ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperScope:                                            ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperMultilevelInheritedMethodScope:                   ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperTypeScope:                                        ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperMultilevelTypeScope:                              ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperExtensionScope:                                   ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperExtensionMultilevelInheritedMethodScope:          ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperExtensionTypeScope:                               ResolutionConfidenceHigh,
	ResolutionStrategySwiftSuperExtensionMultilevelTypeScope:                     ResolutionConfidenceHigh,
}

// resolutionConfidenceFor returns the confidence tier for a strategy.
//
// It panics on an unknown strategy rather than returning a default. Every call
// site passes one of the compile-time constants above, so a panic here can only
// mean a strategy was added without registering it -- which the resolver tests
// catch before any database is written.
func resolutionConfidenceFor(strategy string) string {
	confidence, ok := resolutionConfidenceByStrategy[strategy]
	if !ok {
		panic("store: unregistered edge resolution strategy " + strategy)
	}
	return confidence
}

// binderStrategies lists the strategies the Go-side binder (resolveEdgeTargets)
// can produce, in the order it tries them. The index doubles as the compact
// `strategy_rank` the binder writes per row, so the strategy and confidence
// strings stay out of its per-row payload; binderSetResolvedSQL decodes the rank
// back into them.
//
// Order is part of the meaning of `strategy_rank` only for the lifetime of a
// single transaction (the temp table is recreated per call and dropped before
// commit), so it can be reordered freely -- but every entry must still be a
// registered strategy.
var binderStrategies = []string{
	ResolutionStrategyExactQualified,
	ResolutionStrategyDotTail2,
	ResolutionStrategyDotTail3,
	ResolutionStrategyExactName,
	ResolutionStrategyGoPackageScope,
	ResolutionStrategyTypeScriptModuleScope,
}

// incrementallyRedecidableStrategies is every strategy whose bindings may be
// invalidated by an incremental evidence change. Legacy strategies remain in
// this set so old rows can converge; only dot_suffix is re-created by the
// incremental resolver.
var incrementallyRedecidableStrategies = append(
	append([]string{}, binderStrategies...),
	ResolutionStrategyReceiverMethod,
	ResolutionStrategySlashSuffix,
	ResolutionStrategyDotSuffix,
	ResolutionStrategyModuleImport,
	ResolutionStrategyRustModuleScope,
	ResolutionStrategyRustUseScope,
	ResolutionStrategyRustAssociatedFunction,
	ResolutionStrategyJavaPackageScope,
	ResolutionStrategyJavaImportScope,
	ResolutionStrategyJavaStaticImport,
	ResolutionStrategyJavaConstructor,
	ResolutionStrategyJavaReceiverScope,
	ResolutionStrategyKotlinPackageScope,
	ResolutionStrategyKotlinImportScope,
	ResolutionStrategyKotlinTypeHierarchy,
	ResolutionStrategyKotlinMethodOverride,
	ResolutionStrategyPythonImportScope,
	ResolutionStrategyPythonModuleScope,
	ResolutionStrategyPythonLocalClassScope,
	ResolutionStrategyGoReceiverScope,
	ResolutionStrategyCSharpSameType,
	ResolutionStrategyCSharpThisScope,
	ResolutionStrategyCSharpTypeScope,
	ResolutionStrategyCSharpAliasScope,
	ResolutionStrategyCSharpStaticUsing,
	ResolutionStrategyCSharpTypedReceiver,
	ResolutionStrategyPHPTypeScope,
	ResolutionStrategyPHPAliasStatic,
	ResolutionStrategyPHPSelfStatic,
	ResolutionStrategyPHPThisInstance,
	ResolutionStrategyPHPTypedProperty,
	ResolutionStrategyPHPComposerPSR4,
	ResolutionStrategyRubyImplicitSelf,
	ResolutionStrategyRubyExplicitSelf,
	ResolutionStrategyRubyLexicalConstant,
	ResolutionStrategyRubyConstantPath,
	ResolutionStrategySwiftSelfScope,
	ResolutionStrategySwiftSelfTypeScope,
	ResolutionStrategySwiftClassSelfFinalScope,
	ResolutionStrategySwiftClassSelfTypeFinalScope,
	ResolutionStrategySwiftClassSelfFinalMethodScope,
	ResolutionStrategySwiftClassSelfStaticMethodScope,
	ResolutionStrategySwiftClassSelfFinalClassMethodScope,
	ResolutionStrategySwiftClassSelfTypeStaticMethodScope,
	ResolutionStrategySwiftClassSelfTypeFinalClassMethodScope,
	ResolutionStrategySwiftClassSelfInheritedFinalMethodScope,
	ResolutionStrategySwiftClassSelfMultilevelInheritedFinalMethodScope,
	ResolutionStrategySwiftClassSelfTypeInheritedStaticMethodScope,
	ResolutionStrategySwiftClassSelfTypeMultilevelInheritedStaticMethodScope,
	ResolutionStrategySwiftClassSelfTypeMultilevelInheritedFinalClassMethodScope,
	ResolutionStrategySwiftClassSelfTypeInheritedFinalClassMethodScope,
	ResolutionStrategySwiftInitializerScope,
	ResolutionStrategySwiftSuperScope,
	ResolutionStrategySwiftSuperMultilevelInheritedMethodScope,
	ResolutionStrategySwiftSuperTypeScope,
	ResolutionStrategySwiftSuperMultilevelTypeScope,
	ResolutionStrategySwiftSuperExtensionScope,
	ResolutionStrategySwiftSuperExtensionMultilevelInheritedMethodScope,
	ResolutionStrategySwiftSuperExtensionTypeScope,
	ResolutionStrategySwiftSuperExtensionMultilevelTypeScope,
)

// sqlQuotedList renders a fixed set of identifiers as a SQL literal list.
// Strategy names and symbol kinds are compile-time constants matching [a-z_]+,
// never user input.
func sqlQuotedList(strategies []string) string {
	quoted := make([]string, 0, len(strategies))
	for _, strategy := range strategies {
		quoted = append(quoted, "'"+strategy+"'")
	}
	return "(" + strings.Join(quoted, ", ") + ")"
}

// binderStrategyRank returns the index of a binder strategy in binderStrategies.
// It panics on anything else: the binder has exactly these evidence levels,
// and another appearing here without a rank would silently lose its provenance.
func binderStrategyRank(strategy string) int {
	for rank, candidate := range binderStrategies {
		if candidate == strategy {
			return rank
		}
	}
	panic("store: strategy " + strategy + " is not produced by the Go-side binder")
}

// binderStrategyRankLiteral is binderStrategyRank rendered for direct
// interpolation into statement text.
func binderStrategyRankLiteral(strategy string) string {
	return strconv.Itoa(binderStrategyRank(strategy))
}

// binderSetResolvedSQL is the Go-side binder's counterpart to
// resolverSetResolvedSQL: one SET clause that writes the destination and its
// explanation together, decoding the compact `strategy_rank` back into the
// strategy and confidence strings.
//
// The CASE chains are built from binderStrategies, so adding a binder strategy
// extends the decode automatically and cannot leave a rank unmapped. Decoding
// here rather than storing the strings per row keeps the binder's per-row
// payload at two bound ids plus a one-character rank -- close to what binding an
// edge cost with no provenance at all.
//
// The decode is per row, not per statement: one UPDATE handles a temp table
// holding a mix of ranks.
//
// It assumes the surroundings the binder already has: the update target is
// `edges` and `tmp_edge_resolution` is joined in as `t`.
func binderSetResolvedSQL() string {
	strategyCase := "CASE t.strategy_rank"
	confidenceCase := "CASE t.strategy_rank"
	for rank, strategy := range binderStrategies {
		when := " WHEN " + strconv.Itoa(rank) + " THEN '"
		strategyCase += when + strategy + "'"
		confidenceCase += when + resolutionConfidenceFor(strategy) + "'"
	}
	// No ELSE: every rank the binder writes comes from binderStrategyRank, so an
	// unmapped rank is impossible. Were one to appear, SQLite's NULL result would
	// violate the NOT NULL column and fail loudly rather than store a wrong
	// explanation.
	strategyCase += " END"
	confidenceCase += " END"
	return `SET dst_symbol_id = t.dst_symbol_id,
			resolution_strategy = ` + strategyCase + `,
			resolution_confidence = ` + confidenceCase
}

// resolverSetResolvedSQL is the SET clause every repo-wide strategy UPDATE must
// use. Binding a destination and recording why are one statement, so a strategy
// cannot persist a `dst_symbol_id` it has no explanation for, and two strategies
// cannot disagree about the confidence attached to the same evidence level.
//
// It assumes the surroundings every repo-wide strategy already has: the update
// target is `edges` and the candidate relation is joined in as `r` exposing the
// two nullable candidate ids resolverCandidateAggregatesSQL computes. Which of
// them is written is decided in exactly one place --
// resolverChosenCandidateSQL -- so no strategy can apply the P7 caller-kind rule
// differently from the rest.
//
// The interpolated values are compile-time constants from this file, never
// caller input.
func resolverSetResolvedSQL(strategy string) string {
	return `SET dst_symbol_id = ` + resolverChosenCandidateSQL + `,
			resolution_strategy = '` + strategy + `',
			resolution_confidence = '` + resolutionConfidenceFor(strategy) + `'`
}

// resolverClearResolutionSQL is the assignment list that unbinds an edge. Every
// path that drops a destination must use it, so an edge can never keep the
// provenance of a binding that no longer exists. It is a bare assignment list
// (no `SET`) so callers can compose it.
const resolverClearResolutionSQL = `dst_symbol_id = NULL,
			resolution_strategy = '',
			resolution_confidence = '',
			edge_kind = CASE WHEN edge_kind = 'constructs' AND EXISTS (SELECT 1 FROM files WHERE files.id = edges.file_id AND files.language = 'kotlin') THEN 'calls' ELSE edge_kind END`
