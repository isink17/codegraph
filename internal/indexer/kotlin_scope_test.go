//go:build cgo

package indexer

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/store"
)

func TestKotlinMemberStaysInProvenOwnerPackage(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"a/Service.kt": `package a
class Service { fun run() {} }`,
		"b/Service.kt": `package b
class Service { fun run() {} }`,
		"Caller.kt": `package c
import a.Service
fun call() { Service.run() }`,
	})
	if got := r.edgeState(t, "Caller.kt", "Service.run"); !strings.Contains(got, "a/Service.kt") || strings.Contains(got, "b/Service.kt") {
		t.Fatalf("Service.run = %s", got)
	}
}

func TestKotlinConstructorCallableShadowingLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Shadow.kt": `class Target
fun local() { val Target = {}; Target() }
fun parameter(Target: () -> Unit) { Target() }
fun positive() { Target() }`,
	})
	lines := r.projection(t)
	for _, want := range []string{
		`edge Shadow.kt:local -calls-> "Target" => :: [/]`,
		`edge Shadow.kt:parameter -calls-> "Target" => :: [/]`,
		`edge Shadow.kt:positive -constructs-> "Target" => Shadow.kt:Target(class)`,
	} {
		found := false
		for _, line := range lines {
			if strings.Contains(line, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("projection missing %q: %v", want, lines)
		}
	}
	assertKotlinTargetReferences(t, r, 4)

	r.write(t, "Shadow.kt", `class Target
fun local() { Target() }
fun parameter(Target: () -> Unit) { Target() }
fun positive() { Target() }`)
	r.update(t, "Shadow.kt")
	assertKotlinTargetReferences(t, r, 2, 4)
	r.assertFreshParity(t, "callable shadow removal")

	r.write(t, "Shadow.kt", `class Target
fun local() { val Target = {}; Target() }
fun parameter(Target: () -> Unit) { Target() }
fun positive() { Target() }`)
	r.update(t, "Shadow.kt")
	assertKotlinTargetReferences(t, r, 4)
	r.assertFreshParity(t, "callable shadow rebound")
}

func TestKotlinLexicalCallableShadowScopes(t *testing.T) {
	r := newLifecycleRepo(t, tree{"Shadow.kt": `class Target
fun localClassMember() {
    class Inner {
        val Target = {}
    }
    Target()
}
fun siblingScopes() {
    run { val Target = {}; Target() }
    Target()
}
fun nonCallableParameter(Target: kotlin.Int) { Target() }
fun inferredLambdaParameter(xs: List<() -> Unit>) { xs.forEach { Target -> Target() } }
fun explicitLambdaParameter(xs: List<() -> Unit>) { xs.forEach { Target: () -> Unit -> Target() } }
fun nonCallableLambdaParameter(xs: List<Int>) { xs.forEach { Target: Int -> Target() } }`})
	for _, tc := range []struct {
		line     int
		kind     string
		evidence string
		target   string
	}{
		{line: 6, kind: "constructs", evidence: "Target", target: "Target"},
		{line: 9, kind: "calls", evidence: graph.KotlinCallableShadowEvidence},
		{line: 10, kind: "constructs", evidence: "Target", target: "Target"},
		{line: 12, kind: "constructs", evidence: "Target", target: "Target"},
		{line: 13, kind: "calls", evidence: graph.KotlinUnprovenLambdaParameterEvidence},
		{line: 14, kind: "calls", evidence: graph.KotlinCallableShadowEvidence},
		{line: 15, kind: "constructs", evidence: "Target", target: "Target"},
	} {
		var kind, evidence string
		var target sql.NullString
		err := r.raw(t).QueryRow(`SELECT e.edge_kind,e.evidence,s.name FROM edges e JOIN files f ON f.id=e.file_id LEFT JOIN symbols s ON s.id=e.dst_symbol_id WHERE e.repo_id=? AND f.path='Shadow.kt' AND e.dst_name='Target' AND e.line=?`, r.repoID, tc.line).Scan(&kind, &evidence, &target)
		if err != nil {
			t.Fatalf("edge at Shadow.kt:%d: %v", tc.line, err)
		}
		if kind != tc.kind || evidence != tc.evidence || target.String != tc.target {
			t.Errorf("edge at Shadow.kt:%d = (%q, %q, %q), want (%q, %q, %q)", tc.line, kind, evidence, target.String, tc.kind, tc.evidence, tc.target)
		}
		if tc.target == "" {
			var bound bool
			err := r.raw(t).QueryRow(`SELECT r.symbol_id IS NOT NULL FROM references_tbl r JOIN files f ON f.id=r.file_id WHERE r.repo_id=? AND f.path='Shadow.kt' AND r.ref_kind='call' AND r.qualified_name='Target' AND r.start_line=?`, r.repoID, tc.line).Scan(&bound)
			if err != nil || bound {
				t.Errorf("reference at Shadow.kt:%d bound=%v, err=%v; want unbound", tc.line, bound, err)
			}
		}
	}
	r.assertFreshParity(t, "Kotlin lexical callable shadow scopes")
}

func TestKotlinAmbiguousCallableCandidateDoesNotConstruct(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Types.kt": `class Target`,
		"Callables.kt": `fun Target() {}
fun Target(value: kotlin.Int) {}`,
		"Caller.kt": `fun create() { Target() }`,
	})
	assertJVMUnresolved(t, r, "Caller.kt", "Target")
	r.assertFreshParity(t, "ambiguous callable candidates")
}

func TestKotlinTypedCallableValueShadowing(t *testing.T) {
	r := newLifecycleRepo(t, tree{"Shadow.kt": `class Target
fun create(callback: () -> Unit) {
    val Target: () -> Unit = callback
    Target()
}
fun positive() { Target() }`})
	if got := r.edgeState(t, "Shadow.kt", "Target"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("typed callable shadow = %s", got)
	}
	lines := r.projection(t)
	for _, line := range lines {
		if strings.Contains(line, `Shadow.kt:positive -constructs-> "Target"`) {
			return
		}
	}
	t.Fatalf("typed callable shadow removed positive construction: %v", lines)
}

func assertKotlinTargetReferences(t *testing.T, r *lifecycleRepo, boundLines ...int) {
	t.Helper()
	want := map[int]bool{}
	for _, line := range boundLines {
		want[line] = true
	}
	rows, err := r.raw(t).Query(`SELECT r.start_line, r.symbol_id IS NOT NULL FROM references_tbl r JOIN files f ON f.id=r.file_id WHERE r.repo_id=? AND f.path='Shadow.kt' AND r.ref_kind='call' AND r.qualified_name='Target' ORDER BY r.start_line`, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line int
		var bound bool
		if err := rows.Scan(&line, &bound); err != nil {
			t.Fatal(err)
		}
		if bound != want[line] {
			t.Fatalf("reference Shadow.kt:%d bound=%v, want=%v", line, bound, want[line])
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestKotlinExplicitThisMemberCallResolvesThroughQueries(t *testing.T) {
	const caller = `class UserService {
    fun validate() {}

    fun save() {
        this.validate()
    }
}`
	r := newLifecycleRepo(t, tree{"UserService.kt": caller})

	if got := r.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, "UserService.kt:UserService.validate(function)") {
		t.Fatalf("this.validate = %s, want resolved target", got)
	}
	if got := r.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, "kotlin_package_scope/high") {
		t.Fatalf("this.validate = %s, want Kotlin scope provenance", got)
	}
	assertJVMReference(t, r, "UserService.kt", "this.validate", true)
	db, err := sql.Open(store.SQLiteDriverName(), r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var edgeLine, refLine int
	var contextName string
	if err := db.QueryRowContext(r.ctx, `SELECT e.line,r.start_line,s.qualified_name
		FROM edges e JOIN references_tbl r ON r.file_id=e.file_id AND r.qualified_name=e.dst_name
		JOIN symbols s ON s.id=r.context_symbol_id
		WHERE e.repo_id=? AND e.dst_name='this.validate'`, r.repoID).Scan(&edgeLine, &refLine, &contextName); err != nil {
		t.Fatal(err)
	}
	if edgeLine != 5 || refLine != 5 || contextName != "UserService.save" {
		t.Fatalf("source/reference identity = edge line %d, reference line %d, context %q", edgeLine, refLine, contextName)
	}
	assertJVMQueryRelation(t, r, "UserService.save", "UserService.validate")
	impact, err := r.store.ImpactRadius(context.Background(), r.repoID, []string{"UserService.validate"}, nil, 1, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := impact["symbols"].([]graph.Symbol); len(got) != 2 {
		t.Fatalf("impact symbols = %d, want caller and target", len(got))
	}

	r.write(t, "UserService.kt", "// touched\n"+caller)
	r.update(t, "UserService.kt")
	assertJVMQueryRelation(t, r, "UserService.save", "UserService.validate")
	r.update(t)
	assertJVMQueryRelation(t, r, "UserService.save", "UserService.validate")

	for _, tc := range []struct {
		name, source string
		resolved     bool
	}{
		{"renamed target", `class UserService {
    fun check() {}
    fun save() { this.validate() }
}`, false},
		{"ambiguous overload", `class UserService {
    fun validate() {}
    fun validate(value: Int) {}
    fun save() { this.validate() }
}`, false},
		{"unique target restored", caller, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.write(t, "UserService.kt", tc.source)
			r.update(t, "UserService.kt")
			got := r.edgeState(t, "UserService.kt", "this.validate")
			if tc.resolved {
				if !strings.Contains(got, "UserService.kt:UserService.validate(function)") {
					t.Fatalf("this.validate = %s, want resolved", got)
				}
				assertJVMReference(t, r, "UserService.kt", "this.validate", true)
			} else {
				if !strings.Contains(got, ":: [/] ") && !strings.Contains(got, ":: [/]") {
					t.Fatalf("this.validate = %s, want unresolved", got)
				}
				assertJVMReference(t, r, "UserService.kt", "this.validate", false)
				assertJVMNoQueryRelation(t, r, "UserService.save", "UserService.validate")
			}
			r.assertFreshParity(t, tc.name)
		})
	}

	r.write(t, "UserService.kt", `class UserService {
    fun validate() {}
    fun save() { this.validate() }
		fun other() { service.validate() }
}`)
	r.update(t, "UserService.kt")
	if got := r.edgeState(t, "UserService.kt", "service.validate"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("service.validate = %s, want unresolved", got)
	}
}

func TestKotlinExplicitThisUsesInnermostDeclaredType(t *testing.T) {
	r := newLifecycleRepo(t, tree{"Nested.kt": `class Outer {
    fun validate() {}
    fun save() { this.validate() }

    class Inner {
        fun validate() {}
        fun save() { this.validate() }
        fun other() { service.validate() }
    }
}`})
	if got := r.edgeState(t, "Nested.kt", "this.validate"); !strings.Contains(got, "Nested.kt:Outer.Inner.validate(function)") {
		t.Fatalf("nested this.validate = %s, want inner target", got)
	}
	if got := r.edgeState(t, "Nested.kt", "service.validate"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("service.validate = %s, want unresolved", got)
	}
	assertJVMQueryRelation(t, r, "Outer.Inner.save", "Outer.Inner.validate")
	assertJVMNoQueryRelation(t, r, "Outer.Inner.save", "Outer.validate")
}

func TestKotlinReceiverSoundnessLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"With.kt": `package withcase
class OtherService { fun validate() {} }
class UserService {
    fun validate() {}
    fun withRun(other: OtherService) { with(other) { this.validate() } }
    fun nestedRun(other: OtherService) { with(other) { run { this.validate() } } }
}`,
		"Apply.kt": `package applycase
class OtherService { fun validate() {} }
class UserService {
    fun validate() {}
    fun applyRun(other: OtherService) { other.apply { this.validate() } }
}`,
		"Extension.kt": `package extcase
class OtherService { fun validate() {} }
class UserService {
    fun validate() {}
    fun OtherService.execute() { this.validate() }
}`,
		"Lambda.kt": `package lambdacase
class UserService {
    fun validate() {}
    fun run() { val callback = { this.validate() } }
}`,
		"Typed.kt": `package typedcase
class OtherService { fun validate() {} }
class UserService {
    fun validate() {}
    fun typed() { val callback: OtherService.() -> Unit = { this.validate() } }
}`,
		"Ordinary.kt": `package ordinarycase
class UserService {
    fun validate() {}
    fun ordinary(items: List<Int>, value: Int) {
        items.forEach { this.validate() }
        value.let { this.validate() }
    }
}`,
	})
	for _, path := range []string{"With.kt", "Apply.kt", "Extension.kt", "Typed.kt"} {
		if got := r.edgeState(t, path, "this.validate"); !strings.Contains(got, ":: [/]") {
			t.Fatalf("%s this.validate = %s, want unresolved receiver identity", path, got)
		}
		assertJVMReference(t, r, path, "this.validate", false)
	}
	if got := r.edgeState(t, "Lambda.kt", "this.validate"); !strings.Contains(got, "Lambda.kt:lambdacase.UserService.validate(function)") {
		t.Fatalf("ordinary lambda this.validate = %s, want enclosing target", got)
	}
	assertJVMReference(t, r, "Lambda.kt", "this.validate", true)
	assertJVMQueryRelation(t, r, "lambdacase.UserService.run", "lambdacase.UserService.validate")
	if got := r.edgeState(t, "Ordinary.kt", "this.validate"); !strings.Contains(got, "Ordinary.kt:ordinarycase.UserService.validate(function)") {
		t.Fatalf("call-passed ordinary lambdas this.validate = %s, want enclosing target", got)
	}
	assertJVMReference(t, r, "Ordinary.kt", "this.validate", true)
	r.assertFreshParity(t, "receiver-changing contexts")

	r.write(t, "With.kt", `package withcase
class OtherService { fun validate() {} }
class UserService {
    fun validate() {}
    fun withRun(other: OtherService) { this.validate() }
}`)
	r.update(t, "With.kt")
	if got := r.edgeState(t, "With.kt", "this.validate"); !strings.Contains(got, "With.kt:withcase.UserService.validate(function)") {
		t.Fatalf("ordinary member after lambda removal = %s, want resolved", got)
	}
	assertJVMReference(t, r, "With.kt", "this.validate", true)

	r.write(t, "Extension.kt", `package extcase
class OtherService { fun validate() {} }
class UserService {
    fun validate() {}
    fun execute() { this.validate() }
}`)
	r.update(t, "Extension.kt")
	if got := r.edgeState(t, "Extension.kt", "this.validate"); !strings.Contains(got, "Extension.kt:extcase.UserService.validate(function)") {
		t.Fatalf("ordinary member after extension removal = %s, want resolved", got)
	}
	assertJVMReference(t, r, "Extension.kt", "this.validate", true)
	r.assertFreshParity(t, "receiver context removal")
}

func TestKotlinCrossFileExtensionShadowsOrdinaryLambdaHelper(t *testing.T) {
	const caller = `package p
class UserService {
    fun validate() {}
    fun run(api: ReceiverApi) { api.forEach { this.validate() } }
}`
	const api = `package p
class OtherService { fun validate() {} }
class ReceiverApi
fun ReceiverApi.forEach(action: OtherService.() -> Unit) {}
`
	r := newLifecycleRepo(t, tree{"UserService.kt": caller, "ReceiverApi.kt": api})
	if got := r.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("cross-file custom forEach bound enclosing receiver: %s", got)
	}
	assertJVMReference(t, r, "UserService.kt", "this.validate", false)
	if got := r.edgeState(t, "UserService.kt", "this.validate"); strings.Contains(got, "UserService.validate") || strings.Contains(got, "OtherService.validate") {
		t.Fatalf("cross-file custom forEach fabricated receiver identity: %s", got)
	}
	r.assertFreshParity(t, "cross-file extension")

	const ordinary = `package p
class UserService {
    fun validate() {}
    fun run(items: List<Int>) { items.forEach { this.validate() } }
}`
	standard := newLifecycleRepo(t, tree{"UserService.kt": ordinary, "ReceiverApi.kt": "package p\nclass ReceiverApi\n"})
	if got := standard.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, "UserService.validate") {
		t.Fatalf("standard-library forEach lost support: %s", got)
	}
	assertJVMReference(t, standard, "UserService.kt", "this.validate", true)
	db, err := sql.Open(store.SQLiteDriverName(), standard.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE files SET parser_profile='treesitter:kotlin:v13' WHERE path='UserService.kt'`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	standard.write(t, "ReceiverApi.kt", api)
	if summary := standard.update(t, "ReceiverApi.kt", "UserService.kt"); summary.FilesIndexed == 0 || !strings.Contains(strings.Join(summary.ParserProfileLanguages, ","), "kotlin") {
		t.Fatalf("v13-to-v14 receiver evidence transition = %+v", summary)
	}
	if got := standard.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("same-package custom extension did not withdraw standard helper binding: %s", got)
	}
	assertJVMReference(t, standard, "UserService.kt", "this.validate", false)
	standard.assertFreshParity(t, "custom extension added")

	standard.write(t, "ReceiverApi.kt", "package p\nclass ReceiverApi\nprivate fun ReceiverApi.forEach(action: OtherService.() -> Unit) {}\n")
	standard.update(t, "ReceiverApi.kt", "UserService.kt")
	if got := standard.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, "UserService.validate") {
		t.Fatalf("invisible private extension incorrectly withdrew standard helper binding: %s", got)
	}
	assertJVMReference(t, standard, "UserService.kt", "this.validate", true)
	standard.assertFreshParity(t, "invisible private extension")
}

func TestKotlinCrossFileMemberShadowsOrdinaryLambdaHelper(t *testing.T) {
	const caller = `package p
class UserService {
    fun validate() {}
    fun run(api: ReceiverApi) { api.forEach { this.validate() } }
}`
	const api = `package p
class OtherService { fun validate() {} }
class ReceiverApi {
    fun forEach(action: OtherService.() -> Unit) {}
}
`
	r := newLifecycleRepo(t, tree{"UserService.kt": caller, "ReceiverApi.kt": "package p\nclass ReceiverApi\n"})
	if got := r.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, "UserService.validate") {
		t.Fatalf("standard-library forEach did not resolve before member addition: %s", got)
	}
	r.write(t, "ReceiverApi.kt", api)
	r.update(t, "ReceiverApi.kt")
	if got := r.edgeState(t, "UserService.kt", "this.validate"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("cross-file member forEach bound enclosing receiver: %s", got)
	}
	assertJVMReference(t, r, "UserService.kt", "this.validate", false)
	r.assertFreshParity(t, "cross-file member receiver lambda")
}

func TestKotlinConservativeClassConstructionLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"lib/Types.kt": `package lib
class UserRepository
class Empty()
class Required(val value: kotlin.Int)
class PrivateConstructor private constructor()
class InternalConstructor internal constructor()
abstract class AbstractType
interface Backend
object Singleton
enum class Color { RED }
class Invokable { operator fun invoke(block: () -> Unit) {} }
class Outer { inner class Inner }
class Ambiguous
`,
		"lib/Other.kt": `package lib
class Ambiguous
`,
		"Caller.kt": `package app
import lib.UserRepository
import lib.Empty
import lib.Required
import lib.PrivateConstructor
import lib.InternalConstructor
import lib.AbstractType
import lib.Backend
import lib.Singleton
import lib.Color
import lib.Invokable
import lib.Outer.Inner
import lib.Ambiguous
class UserService {
    fun create() { UserRepository() }
    fun empty() { Empty() }
    fun required() { Required(1) }
    fun privateConstructor() { PrivateConstructor() }
    fun internalConstructor() { InternalConstructor() }
    fun abstractType() { AbstractType() }
    fun backend() { Backend() }
    fun singleton() { Singleton() }
    fun enumType() { Color() }
    fun trailingLambda() { Invokable() {} }
    fun innerType() { Inner() }
    fun ambiguous() { Ambiguous() }
}`,
	})
	for _, tc := range []struct {
		name, target string
		bound        bool
	}{
		{"UserRepository", "lib.UserRepository", true},
		{"Empty", "lib.Empty", true},
		{"Required", "lib.Required", false},
		{"PrivateConstructor", "lib.PrivateConstructor", false},
		{"InternalConstructor", "lib.InternalConstructor", false},
		{"AbstractType", "lib.AbstractType", false},
		{"Backend", "lib.Backend", false},
		{"Singleton", "lib.Singleton", false},
		{"Color", "lib.Color", false},
		{"Invokable", "lib.Invokable", false},
		{"Inner", "lib.Outer.Inner", false},
		{"Ambiguous", "lib.Ambiguous", false},
	} {
		state := r.edgeState(t, "Caller.kt", tc.name)
		if tc.bound && !strings.Contains(state, tc.target) {
			t.Errorf("%s = %s", tc.name, state)
		}
		if !tc.bound && !strings.Contains(state, ":: [/]") {
			t.Errorf("%s = %s", tc.name, state)
		}
	}
	callers, err := r.store.FindCallers(context.Background(), r.repoID, "lib.UserRepository", 0, 10, 0)
	if err != nil || len(callers) != 1 || callers[0].QualifiedName != "app.UserService.create" {
		t.Fatalf("constructor callers = %#v, %v", callers, err)
	}
	callees, err := r.store.FindCallees(context.Background(), r.repoID, "app.UserService.create", 0, 10, 0)
	if err != nil || len(callees) != 1 || callees[0].QualifiedName != "lib.UserRepository" {
		t.Fatalf("constructor callees = %#v, %v", callees, err)
	}
	var referenceTarget string
	if err := r.raw(t).QueryRow(`SELECT s.qualified_name FROM references_tbl r JOIN symbols s ON s.id=r.symbol_id JOIN files f ON f.id=r.file_id WHERE r.repo_id=? AND f.path='Caller.kt' AND r.name='UserRepository'`, r.repoID).Scan(&referenceTarget); err != nil || referenceTarget != "lib.UserRepository" {
		t.Fatalf("constructor reference target = %q, %v; want lib.UserRepository", referenceTarget, err)
	}
	impact, err := r.store.ImpactRadius(context.Background(), r.repoID, []string{"lib.UserRepository"}, nil, 1, 10, 0)
	if err != nil || impact == nil {
		t.Fatalf("constructor impact = %#v, %v", impact, err)
	}
	r.assertFreshParity(t, "initial Kotlin construction")
	r.write(t, "lib/Other.kt", "package lib\nclass Other\n")
	r.update(t, "lib/Other.kt")
	if got := r.edgeState(t, "Caller.kt", "Ambiguous"); !strings.Contains(got, "lib/Types.kt") {
		t.Fatalf("ambiguity removal did not rebind: %s", got)
	}
	r.write(t, "lib/Types.kt", "package lib\nclass UserRepository(val value: kotlin.Int)\nclass Empty()\nclass Required(val value: kotlin.Int)\nabstract class AbstractType\ninterface Backend\nobject Singleton\nclass Ambiguous\n")
	r.update(t, "lib/Types.kt")
	if got := r.edgeState(t, "Caller.kt", "UserRepository"); !strings.Contains(got, ":: [/]") {
		t.Fatalf("constructor arity removal unexpectedly remained bound: %s", got)
	}
	var cleared sql.NullInt64
	if err := r.raw(t).QueryRow(`SELECT symbol_id FROM references_tbl r JOIN files f ON f.id=r.file_id WHERE r.repo_id=? AND f.path='Caller.kt' AND r.name='UserRepository'`, r.repoID).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Valid {
		t.Fatalf("constructor reference retained stale target %d", cleared.Int64)
	}
	r.assertFreshParity(t, "constructor proof removal")
}

func TestKotlinConstructionHonorsFilePrivateClassVisibility(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"lib/Types.kt": `package lib
class PublicTarget
private class FilePrivateTarget`,
		"lib/Caller.kt": `package lib
private class SameFilePrivateTarget
fun create() { PublicTarget(); FilePrivateTarget(); SameFilePrivateTarget() }`,
	})
	for _, tc := range []struct {
		name, want string
		bound      bool
	}{
		{"public class", "PublicTarget", true},
		{"private class in another file", "FilePrivateTarget", false},
		{"private class in same file", "SameFilePrivateTarget", true},
	} {
		got := r.edgeState(t, "lib/Caller.kt", tc.want)
		if tc.bound && !strings.Contains(got, "lib/") {
			t.Errorf("%s = %s, want visible class target", tc.name, got)
		}
		if !tc.bound && !strings.Contains(got, ":: [/]") {
			t.Errorf("%s = %s, want unresolved private class target", tc.name, got)
		}
	}
	r.assertFreshParity(t, "Kotlin class visibility")
}

func TestCG142KotlinInterfaceDispatchObservation(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Call.kt": `package demo
interface Call { fun execute(): Response }
interface Response
class RealCall : Call { override fun execute(): Response = ResponseImpl() }
class OtherCall : Call {
 override fun execute(): Response = ResponseImpl()
}

class ResponseImpl : Response
open class Base
class Derived : Base()`,
		"Factory.kt": `package demo
fun newCall(): Call = RealCall()
fun run(): Response = newCall().execute()`,
	})
	projection := strings.Join(r.projection(t), "\n")
	if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall" => Factory.kt:demo.newCall(function)`) {
		t.Fatalf("run lost statically provable newCall edge: %s", projection)
	}
	if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.Call.execute(function)`) {
		t.Fatalf("interface dispatch did not resolve to its declared target: %s", projection)
	}
	rows, err := r.raw(t).Query(`SELECT f.path, s.qualified_name FROM symbols s JOIN files f ON f.id=s.file_id WHERE s.repo_id=? AND s.qualified_name IN ('demo.Call.execute','demo.RealCall.execute','demo.OtherCall.execute')`, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var path, qualified string
		if err := rows.Scan(&path, &qualified); err != nil {
			t.Fatal(err)
		}
		got[qualified] = true
	}
	for _, qualified := range []string{"demo.Call.execute", "demo.RealCall.execute", "demo.OtherCall.execute"} {
		if !got[qualified] {
			t.Fatalf("missing persisted symbol %s", qualified)
		}
	}
	rows.Close()
	rows, err = r.raw(t).Query(`SELECT src.qualified_name, COALESCE(dst.qualified_name,''), e.edge_kind, e.resolution_confidence
		FROM edges e JOIN symbols src ON src.id=e.src_symbol_id LEFT JOIN symbols dst ON dst.id=e.dst_symbol_id
		WHERE e.repo_id=? AND e.edge_kind=? ORDER BY src.qualified_name, dst.qualified_name`, r.repoID, "type_hierarchy")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var hierarchy []string
	for rows.Next() {
		var src, dst, kind, confidence string
		if err := rows.Scan(&src, &dst, &kind, &confidence); err != nil {
			t.Fatal(err)
		}
		if confidence != "high" || kind != "type_hierarchy" {
			t.Fatalf("invalid hierarchy edge %s -> %s: kind=%q confidence=%q", src, dst, kind, confidence)
		}
		hierarchy = append(hierarchy, src+"->"+dst)
	}
	wantHierarchy := []string{"demo.Derived->demo.Base", "demo.OtherCall->demo.Call", "demo.RealCall->demo.Call", "demo.ResponseImpl->demo.Response"}
	if !reflect.DeepEqual(hierarchy, wantHierarchy) {
		t.Fatalf("hierarchy edges = %v, want %v", hierarchy, wantHierarchy)
	}
	rows.Close()
	rows, err = r.raw(t).Query(`SELECT src.qualified_name, dst.qualified_name, e.edge_kind, e.resolution_strategy
		FROM edges e JOIN symbols src ON src.id=e.src_symbol_id JOIN symbols dst ON dst.id=e.dst_symbol_id
		WHERE e.repo_id=? AND e.edge_kind=? ORDER BY src.qualified_name`, r.repoID, "method_override")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var overrides []string
	for rows.Next() {
		var src, dst, kind, strategy string
		if err := rows.Scan(&src, &dst, &kind, &strategy); err != nil {
			t.Fatal(err)
		}
		if kind != "method_override" || strategy != "kotlin_method_override" {
			t.Fatalf("invalid override %s->%s kind=%q strategy=%q", src, dst, kind, strategy)
		}
		overrides = append(overrides, src+"->"+dst)
	}
	if !reflect.DeepEqual(overrides, []string{"demo.OtherCall.execute->demo.Call.execute", "demo.RealCall.execute->demo.Call.execute"}) {
		t.Fatalf("override edges = %v", overrides)
	}
	callers, err := r.store.FindCallers(r.ctx, r.repoID, "demo.Call", 0, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(callers) != 0 {
		t.Fatalf("structural hierarchy leaked into call callers: %#v", callers)
	}
	callID := int64(0)
	if err := r.raw(t).QueryRow(`SELECT id FROM symbols WHERE repo_id=? AND qualified_name='demo.Call'`, r.repoID).Scan(&callID); err != nil {
		t.Fatal(err)
	}
	runID := int64(0)
	if err := r.raw(t).QueryRow(`SELECT id FROM symbols WHERE repo_id=? AND qualified_name='demo.run'`, r.repoID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	neighbors, err := r.store.FindContextNeighbors(r.ctx, r.repoID, []store.ContextSeed{{SymbolID: callID}, {SymbolID: runID}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(neighbors) != 2 || len(neighbors[0].Callers) != 0 || len(neighbors[0].Callees) != 0 {
		t.Fatalf("hierarchy leaked into context neighbors: %#v", neighbors)
	}
	if !slices.ContainsFunc(neighbors[1].Callees, func(s graph.Symbol) bool { return s.QualifiedName == "demo.newCall" }) {
		t.Fatalf("ordinary call neighbor missing from context: %#v", neighbors[1].Callees)
	}
	r.assertFreshParity(t, "CG142 interface dispatch observation")
}

func TestM3KotlinStaticReceiverResolvesDeclaredInterfaceMethod(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Call.kt": `package demo
interface Call { fun execute(): Response }
interface Response
class RealCall : Call { override fun execute(): Response = ResponseImpl() }
class OtherCall : Call { override fun execute(): Response = ResponseImpl() }
class ResponseImpl : Response`,
		"Factory.kt": `package demo
fun newCall(): Call = RealCall()
fun run(): Response = newCall().execute()`})
	projection := strings.Join(r.projection(t), "\n")
	if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.Call.execute(function)`) {
		t.Fatalf("static receiver did not resolve to declared interface method: %s", projection)
	}
	if strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.RealCall.execute`) || strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.OtherCall.execute`) {
		t.Fatalf("static receiver resolved to runtime implementation: %s", projection)
	}
	r.write(t, "Factory.kt", `package demo
fun newCall(): Response = ResponseImpl()
fun run(): Response = newCall().execute()`)
	r.update(t, "Factory.kt")
	if strings.Contains(strings.Join(r.projection(t), "\n"), `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.Call.execute`) {
		t.Fatal("return-type mutation retained stale static receiver edge")
	}
	r.write(t, "Factory.kt", `package demo
fun newCall(): Call = RealCall()
fun run(): Response = newCall().execute()`)
	r.update(t, "Factory.kt")
	r.remove(t, "Call.kt")
	r.update(t, "Call.kt")
	if strings.Contains(strings.Join(r.projection(t), "\n"), `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.Call.execute`) {
		t.Fatal("provider deletion retained static receiver edge")
	}
	r.write(t, "Call.kt", `package demo
interface Call { fun execute(): Response }
interface Response
class RealCall : Call { override fun execute(): Response = ResponseImpl() }
class OtherCall : Call { override fun execute(): Response = ResponseImpl() }
class ResponseImpl : Response`)
	r.update(t, "Call.kt")
	if !strings.Contains(strings.Join(r.projection(t), "\n"), `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.Call.execute(function)`) {
		t.Fatal("provider re-add did not immediately restore static receiver")
	}
	r.update(t)
	r.assertFreshParity(t, "M3 static receiver")
}

func TestM3KotlinStaticReceiverRefusesUnprovenForms(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files tree
	}{
		{"ambiguous receiver type", tree{
			"A.kt": `package demo
interface Call { fun execute(): Response }
interface Response`,
			"B.kt": `package demo
interface Call`,
			"Factory.kt": `package demo
fun newCall(): Call = TODO()
fun run(): Response = newCall().execute()`}},
		{"generic receiver factory", tree{
			"Call.kt": `package demo
interface Call { fun execute(): Response }
interface Response
fun <T> newCall(): T = TODO()`,
			"Factory.kt": `package demo
fun run(): Response = newCall<Call>().execute()`}},
		{"extension target", tree{
			"Call.kt": `package demo
interface Call
interface Response
fun Call.execute(): Response = TODO()`,
			"Factory.kt": `package demo
fun newCall(): Call = TODO()
fun run(): Response = newCall().execute()`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tc.files)
			projection := strings.Join(r.projection(t), "\n")
			if !strings.Contains(projection, `Factory.kt:demo.run -calls->`) || !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => :: [/]`) && !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall<Call>().execute" => :: [/]`) {
				t.Fatalf("unproven receiver was not retained as unresolved: %s", projection)
			}
			r.assertFreshParity(t, tc.name)
		})
	}
}

func TestM3KotlinStaticReceiverUsesFactoryIdentityAndUniqueTargetEvidence(t *testing.T) {
	newRepo := func(t *testing.T, call string) *lifecycleRepo {
		t.Helper()
		return newLifecycleRepo(t, tree{
			"provider/Call.kt": `package provider
			interface Call { ` + call + ` }`,
			"demo/Call.kt": `package demo
			interface Call { fun execute(): Call }`,
			"Factory.kt": `package demo
import provider.Call
fun newCall(): Call = TODO()
			fun run(): Call = newCall().execute()`,
		})
	}
	assertUnresolved := func(t *testing.T, r *lifecycleRepo) {
		t.Helper()
		projection := strings.Join(r.projection(t), "\n")
		if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => :: [/]`) {
			t.Fatalf("receiver was not unresolved: %s", projection)
		}
	}

	t.Run("explicit provider deletion and re-addition", func(t *testing.T) {
		r := newRepo(t, "fun execute(): Call")
		want := `Factory.kt:demo.run -calls-> "newCall().execute" => provider/Call.kt:provider.Call.execute(function)`
		if !strings.Contains(strings.Join(r.projection(t), "\n"), want) {
			t.Fatalf("explicit provider did not win over same-package type: %s", strings.Join(r.projection(t), "\n"))
		}
		r.remove(t, "provider/Call.kt")
		r.update(t, "provider/Call.kt")
		assertUnresolved(t, r)
		r.write(t, "provider/Call.kt", `package provider
interface Call { fun execute(): Call }`)
		r.update(t, "provider/Call.kt")
		if !strings.Contains(strings.Join(r.projection(t), "\n"), want) {
			t.Fatalf("explicit provider did not recover immediately: %s", strings.Join(r.projection(t), "\n"))
		}
	})

	for _, tc := range []struct {
		name string
		call string
	}{
		{"competing overloads", "fun execute(): Call\nfun execute(value: Call): Call"},
		{"wrong target arity", "fun execute(value: Call): Call"},
		{"unsupported vararg", "fun execute(vararg values: Call): Call"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertUnresolved(t, newRepo(t, tc.call)) })
	}
}

func TestM3KotlinStaticReceiverTypeCandidatesDoNotRepeatAcrossNameBatches(t *testing.T) {
	var factory strings.Builder
	factory.WriteString("package demo\nfun newCall(): Call = TODO()\nfun run(): Response = newCall().execute()\n")
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&factory, "fun unrelated%d(): Response = TODO()\nfun use%d(): Response = unrelated%d()\n", i, i, i)
	}
	r := newLifecycleRepo(t, tree{
		"Call.kt": `package demo
interface Call { fun execute(): Response }
interface Response`,
		"Factory.kt": factory.String(),
	})
	want := `Factory.kt:demo.run -calls-> "newCall().execute" => Call.kt:demo.Call.execute(function)`
	if !strings.Contains(strings.Join(r.projection(t), "\n"), want) {
		t.Fatal("unique static receiver was lost across name batches")
	}
	r.assertFreshParity(t, "M3 type candidate batching")
}

func TestM3KotlinStaticReceiverRefusesCallerFactoryShadowing(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Call.kt": `package demo
interface Call { fun execute(): Response }
interface Response
fun newCall(): Call = TODO()`,
		"Other.kt": `package other
import demo.Call
fun newCall(): Call = TODO()`,
		"Factory.kt": `package demo
import other.newCall
fun run(): Response = newCall().execute()`,
	})
	projection := strings.Join(r.projection(t), "\n")
	if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => :: [/]`) {
		t.Fatalf("caller-scope factory shadow was resolved: %s", projection)
	}
}

func TestM3KotlinStaticReceiverRefusesLocalCallableShadowing(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Call.kt": `package demo
interface Call { fun execute(): Response }
interface OtherCall { fun execute(): Response }
interface Response
fun newCall(): Call = TODO()`,
		"Factory.kt": `package demo
fun run(): Response {
    val newCall: () -> OtherCall = TODO()
    return newCall().execute()
}`,
	})
	projection := strings.Join(r.projection(t), "\n")
	if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => :: [/]`) {
		t.Fatalf("local callable shadow was resolved: %s", projection)
	}
	var outerID int64
	if err := r.raw(t).QueryRow(`SELECT e.id FROM edges e JOIN files f ON f.id=e.file_id WHERE e.repo_id=? AND f.path='Factory.kt' AND e.dst_name='newCall().execute'`, r.repoID).Scan(&outerID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.raw(t).Exec(`UPDATE edges SET dst_symbol_id=NULL,resolution_strategy='',resolution_confidence='' WHERE id=?`, outerID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.ResolveEdgesForPathsAndNames(r.ctx, r.repoID, nil, []string{"newCall().execute"}); err != nil {
		t.Fatal(err)
	}
	projection = strings.Join(r.projection(t), "\n")
	if !strings.Contains(projection, `Factory.kt:demo.run -calls-> "newCall().execute" => :: [/]`) {
		t.Fatalf("scoped outer-only resolution ignored persisted shadow evidence: %s", projection)
	}
	r.write(t, "Call.kt", `package demo
interface Call { fun execute(value: Response): Response }
interface OtherCall { fun execute(): Response }
interface Response
fun newCall(): Call = TODO()`)
	r.update(t, "Call.kt")
	if !strings.Contains(strings.Join(r.projection(t), "\n"), `Factory.kt:demo.run -calls-> "newCall().execute" => :: [/]`) {
		t.Fatal("provider mutation changed shadow refusal")
	}
	r.write(t, "Call.kt", `package demo
interface Call { fun execute(): Response }
interface OtherCall { fun execute(): Response }
interface Response
fun newCall(): Call = TODO()`)
	r.update(t, "Call.kt")
	r.assertFreshParity(t, "local shadow provider lifecycle")
}

func TestCG142KotlinHierarchyExplicitImportLifecycle(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"Call.kt":     "package demo\ninterface Call",
		"Consumer.kt": "package demo\nimport external.Call\nclass RealCall : Call",
	})
	assertHierarchy := func(want string) {
		var got string
		err := r.raw(t).QueryRow(`SELECT COALESCE(dst.qualified_name,'') FROM edges e LEFT JOIN symbols src ON src.id=e.src_symbol_id LEFT JOIN symbols dst ON dst.id=e.dst_symbol_id WHERE e.repo_id=? AND src.qualified_name='demo.RealCall' AND e.edge_kind='type_hierarchy'`, r.repoID).Scan(&got)
		if want == "" {
			if err == nil && got != "" {
				t.Fatalf("hierarchy unexpectedly resolved to %q", got)
			}
			return
		}
		if err != nil || got != want {
			t.Fatalf("hierarchy target=%q err=%v want=%q", got, err, want)
		}
	}
	assertHierarchy("")
	r.write(t, "External.kt", "package external\ninterface Call")
	r.update(t, "External.kt")
	assertHierarchy("external.Call")
	r.remove(t, "External.kt")
	r.update(t, "External.kt")
	assertHierarchy("")
	r.write(t, "External.kt", "package external\ninterface Call")
	r.update(t, "External.kt")
	assertHierarchy("external.Call")
	r.write(t, "Other.kt", "package external\ninterface Call")
	r.update(t, "Other.kt")
	assertHierarchy("")
	r.assertFreshParity(t, "hierarchy explicit-import lifecycle")
}

func TestCG142KotlinOverrideIdentityAndPersistedLifecycle(t *testing.T) {
	parent := `package api
class Request
class Result
interface Parent { fun run(x: Request): Result }`
	child := `package impl
import api.Parent
import api.Request
import api.Result
class Child : Parent { override fun run(x: Request): Result = Result() }`
	r := newLifecycleRepo(t, tree{"api/Parent.kt": parent, "impl/Child.kt": child})
	stage := "initial"
	assertOverride := func(want bool) {
		var n int
		err := r.raw(t).QueryRow(`SELECT COUNT(*) FROM edges e JOIN symbols s ON s.id=e.src_symbol_id JOIN symbols dst ON dst.id=e.dst_symbol_id WHERE e.repo_id=? AND s.qualified_name='impl.Child.run' AND e.edge_kind='method_override' AND e.resolution_confidence='high'`, r.repoID).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if (want && n != 1) || (!want && n != 0) {
			t.Fatalf("stage=%s override resolved=%v, want %v", stage, n == 1, want)
		}
	}
	assertOverride(true)

	// The parent declaration is already persisted; changing only its type must
	// clear the old high-confidence override on the incremental path.
	r.write(t, "api/Parent.kt", `package api
class Request
class Result
class Other
interface Parent { fun run(x: Other): Result }`)
	stage = "parent change"
	r.update(t, "api/Parent.kt")
	assertOverride(false)
	r.assertFreshParity(t, "parent signature change")

	// Re-add the exact provider and prove the edge can be recomputed.
	r.write(t, "api/Parent.kt", parent)
	r.update(t, "api/Parent.kt")
	assertOverride(true)
	r.remove(t, "api/Parent.kt")
	r.update(t, "api/Parent.kt")
	assertOverride(false)
	r.assertFreshParity(t, "parent deletion")
	r.write(t, "api/Parent.kt", parent)
	r.update(t, "api/Parent.kt")
	assertOverride(true)

	// Same spelling, different authenticated provider: ambiguity must refuse.
	r.write(t, "other/Request.kt", "package api\nclass Request")
	r.update(t, "other/Request.kt")
	assertOverride(false)
	r.assertFreshParity(t, "competing type identity")

	r.remove(t, "other/Request.kt")
	r.update(t, "other/Request.kt")
	assertOverride(true)
	// Unknown evidence and non-contiguous slots are refused by an actual resolver run.
	if _, err := r.raw(t).Exec(`UPDATE jvm_callable_type_evidence SET syntax_state='unknown' WHERE repo_id=? AND symbol_id=(SELECT id FROM symbols WHERE repo_id=? AND qualified_name='impl.Child.run') AND position='parameter' AND ordinal=0`, r.repoID, r.repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.raw(t).Exec(`UPDATE edges SET dst_symbol_id=NULL,resolution_confidence='unresolved',resolution_strategy='' WHERE repo_id=? AND edge_kind='method_override'`, r.repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.ResolveEdgesForPathsAndNames(r.ctx, r.repoID, []string{"impl/Child.kt"}, nil); err != nil {
		t.Fatal(err)
	}
	assertOverride(false)
	if _, err := r.raw(t).Exec(`UPDATE jvm_callable_type_evidence SET syntax_state='known' WHERE repo_id=? AND symbol_id=(SELECT id FROM symbols WHERE repo_id=? AND qualified_name='impl.Child.run') AND position='parameter' AND ordinal=0`, r.repoID, r.repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.ResolveEdgesForPathsAndNames(r.ctx, r.repoID, []string{"impl/Child.kt"}, nil); err != nil {
		t.Fatal(err)
	}
	assertOverride(true)
	if _, err := r.raw(t).Exec(`UPDATE jvm_callable_type_evidence SET ordinal=99 WHERE repo_id=? AND symbol_id=(SELECT id FROM symbols WHERE repo_id=? AND qualified_name='impl.Child.run') AND position='parameter'`, r.repoID, r.repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.raw(t).Exec(`UPDATE edges SET dst_symbol_id=NULL,resolution_confidence='unresolved',resolution_strategy='' WHERE repo_id=? AND edge_kind='method_override'`, r.repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.ResolveEdgesForPathsAndNames(r.ctx, r.repoID, []string{"impl/Child.kt"}, nil); err != nil {
		t.Fatal(err)
	}
	assertOverride(false)
}

func TestCG142KotlinOverrideCallableShapeRefusesUnsupportedPersistedForms(t *testing.T) {
	for _, tc := range []struct {
		name, parentMethod, childMethod string
		want                            int
	}{
		{"ordinary compatible", "fun run(x: Request): Result", "override fun run(x: Request): Result = Result()", 1},
		{"suspend parent ordinary child", "suspend fun run(x: Request): Result", "override fun run(x: Request): Result = Result()", 0},
		{"vararg parent ordinary child", "fun run(vararg x: Request): Result", "override fun run(x: Request): Result = Result()", 0},
		{"matching suspend shape", "suspend fun run(x: Request): Result", "override suspend fun run(x: Request): Result = Result()", 0},
		{"matching vararg shape", "fun run(vararg x: Request): Result", "override fun run(vararg x: Request): Result = Result()", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifecycleRepo(t, tree{
				"api/Parent.kt": "package api\nclass Request\nclass Result\ninterface Parent { " + tc.parentMethod + " }",
				"impl/Child.kt": "package impl\nimport api.Parent\nimport api.Request\nimport api.Result\nclass Child : Parent { " + tc.childMethod + " }",
			})
			var got int
			if err := r.raw(t).QueryRow(`SELECT COUNT(*) FROM edges e JOIN symbols s ON s.id=e.src_symbol_id JOIN symbols d ON d.id=e.dst_symbol_id WHERE e.repo_id=? AND s.qualified_name='impl.Child.run' AND e.edge_kind='method_override' AND e.resolution_confidence='high'`, r.repoID).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("high-confidence method_override count=%d, want %d", got, tc.want)
			}
			r.assertFreshParity(t, tc.name)
		})
	}
}
