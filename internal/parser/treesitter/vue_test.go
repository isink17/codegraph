//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestVueAdapterIndexesScriptsOnly(t *testing.T) {
	parsed, err := NewVue().Parse(context.Background(), "App.vue", []byte(`<script setup lang="ts">import { ref } from "vue"; export function add(x: number) { return x + 1; }</script><template>{{ add(1) }}</template><style>.x{}</style>`))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 1 || parsed.Symbols[0].Name != "add" || parsed.Symbols[0].Language != "vue" {
		t.Fatalf("symbols = %+v", parsed.Symbols)
	}
	for _, ref := range parsed.References {
		if ref.Name == "add" {
			t.Fatal("template call leaked into script references")
		}
	}
}

func TestVueAdapterRejectsUnsupportedScriptAttributes(t *testing.T) {
	parsed, err := NewVue().Parse(context.Background(), "App.vue", []byte(`<script src="./x.ts">export function hidden(){}</script>`))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 0 || len(parsed.References) != 0 {
		t.Fatalf("unsupported source produced evidence: %+v", parsed)
	}
}

func TestVueAdapterRejectsAmbiguousScriptTags(t *testing.T) {
	for _, source := range []string{
		`<script lang="ts" lang="js">export function hidden(){}</script>`,
		`<script lang=tsx>export function hidden(){}</script>`,
		`<script lang="ts" ???>export function hidden(){}</script>`,
	} {
		parsed, err := NewVue().Parse(context.Background(), "App.vue", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		if len(parsed.Symbols) != 0 || len(parsed.References) != 0 {
			t.Fatalf("ambiguous source produced evidence: %+v", parsed)
		}
	}
}

func TestVueAdapterIgnoresCommentAndNestedScriptText(t *testing.T) {
	source := []byte(`<!-- <script>export function commentOnly(){}</script> -->
<template><div><script>export function nested(){}</script></div></template>`)
	parsed, err := NewVue().Parse(context.Background(), "App.vue", source)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 0 || len(parsed.References) != 0 {
		t.Fatalf("non-root script text produced evidence: %+v", parsed)
	}
}

func TestVueAdapterRejectsDuplicateOrdinaryScripts(t *testing.T) {
	source := []byte(`<script>export function first(){}</script><script>export function second(){}</script>`)
	parsed, err := NewVue().Parse(context.Background(), "App.vue", source)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 0 || len(parsed.References) != 0 {
		t.Fatalf("duplicate ordinary scripts produced evidence: %+v", parsed)
	}
}

func TestVueAdapterIgnoresClosingTagsInsideScriptLexemes(t *testing.T) {
	source := []byte(`<script>
const text = "</script>";
// </script>
const re = /<\/script>/;
export function retained() {}
</script>`)
	parsed, err := NewVue().Parse(context.Background(), "App.vue", source)
	if err != nil {
		t.Fatal(err)
	}
	for _, symbol := range parsed.Symbols {
		if symbol.Name == "retained" {
			return
		}
	}
	t.Fatalf("closing-tag text truncated script: %+v", parsed.Symbols)
}

func TestVueAdapterIgnoresClosingTagsInsideRegexLiterals(t *testing.T) {
	source := []byte(`<script>
const url = /https?:\\/\\/example.com/;
export function retained() {}
</script>`)
	parsed, err := NewVue().Parse(context.Background(), "App.vue", source)
	if err != nil {
		t.Fatal(err)
	}
	for _, symbol := range parsed.Symbols {
		if symbol.Name == "retained" {
			return
		}
	}
	t.Fatalf("regex text truncated script: %+v", parsed.Symbols)
}

func TestVueAdapterIgnoresRegexAfterReturnAndRejectsMalformedClose(t *testing.T) {
	source := []byte(`<script>
function value() { return /<\/script>/; }
export function retained() {}
</script>`)
	parsed, err := NewVue().Parse(context.Background(), "App.vue", source)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, symbol := range parsed.Symbols {
		found = found || symbol.Name == "retained"
	}
	if !found {
		t.Fatalf("regex after return truncated script: %+v", parsed.Symbols)
	}
	malformed, err := NewVue().Parse(context.Background(), "App.vue", []byte(`<script>export function hidden() {}</script foo>`))
	if err != nil {
		t.Fatal(err)
	}
	if len(malformed.Symbols) != 0 {
		t.Fatalf("malformed closing tag produced evidence: %+v", malformed.Symbols)
	}
}
