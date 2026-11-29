//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestAstroAdapterIndexesFrontmatterOnly(t *testing.T) {
	parsed, err := NewAstro().Parse(context.Background(), "Page.astro", []byte("---\nexport function load() { return 1; }\n---\n<div>{load()}</div><style>.x{}</style>"))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 1 || parsed.Symbols[0].Name != "load" || parsed.Symbols[0].Language != "astro" {
		t.Fatalf("symbols = %+v", parsed.Symbols)
	}
	for _, ref := range parsed.References {
		if ref.Name == "load" {
			t.Fatal("template call leaked into frontmatter references")
		}
	}
}

func TestAstroAdapterRejectsAmbiguousFrontmatter(t *testing.T) {
	for _, source := range []string{"---\nexport function hidden(){}", "<!-- comment -->\n---\nexport function hidden(){}\n---"} {
		parsed, err := NewAstro().Parse(context.Background(), "Page.astro", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		if len(parsed.Symbols) != 0 || len(parsed.References) != 0 {
			t.Fatalf("unsupported source produced evidence: %+v", parsed)
		}
	}
}

func TestAstroAdapterIgnoresDelimiterTextInJavaScriptLexicalContexts(t *testing.T) {
	for _, source := range [][]byte{
		[]byte("---\nconst text = `\n---\n`;\nexport function hidden(){}\n---"),
		[]byte("---\n/*\n---\n*/\nexport function hidden(){}\n---"),
		[]byte("---\nconst re = /[/*]/;\nexport function hidden(){}\n---"),
		[]byte("---\nconst ratio = total / count;\nexport function hidden(){}\n---"),
		[]byte("---\nreturn /---/.test(value);\nexport function hidden(){}\n---"),
		[]byte("---\nif (ok) /---/.test(value);\nexport function hidden(){}\n---"),
		[]byte("---\n/---/.test(value);\nexport function hidden(){}\n---"),
	} {
		parsed, err := NewAstro().Parse(context.Background(), "Page.astro", source)
		if err != nil {
			t.Fatal(err)
		}
		if len(parsed.Symbols) != 1 || parsed.Symbols[0].Name != "hidden" {
			t.Fatalf("symbols = %+v", parsed.Symbols)
		}
	}
}
