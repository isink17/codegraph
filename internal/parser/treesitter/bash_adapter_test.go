//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestBashAdapterExtractsFunctionsCommandsAndSource(t *testing.T) {
	parsed, err := NewBash().Parse(context.Background(), "build.sh", []byte("build(){ echo hi; }\nbuild\nsource ./common.sh\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 1 || parsed.Symbols[0].Name != "build" {
		t.Fatalf("symbols = %+v", parsed.Symbols)
	}
	if len(parsed.References) != 4 || parsed.References[0].Name != "echo" || parsed.References[1].Name != "build" || parsed.References[2].Name != "source" || parsed.References[3].Kind != "import" || parsed.References[3].Name != "./common.sh" {
		t.Fatalf("references = %+v", parsed.References)
	}
	if len(parsed.Imports) != 1 || parsed.Imports[0] != "./common.sh" {
		t.Fatalf("imports = %+v", parsed.Imports)
	}
}

func TestBashAdapterKeepsQuotedLiteralSourceTargets(t *testing.T) {
	parsed, err := NewBash().Parse(context.Background(), "build.sh", []byte("source \"./common.sh\"\n. 'env.sh'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Imports) != 2 || parsed.Imports[0] != "./common.sh" || parsed.Imports[1] != "env.sh" {
		t.Fatalf("imports = %+v", parsed.Imports)
	}
}

func TestBashAdapterRejectsDynamicSourceTargets(t *testing.T) {
	parsed, err := NewBash().Parse(context.Background(), "build.sh", []byte("source \"$FILE\"\nsource \"$(discover)\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Imports) != 0 {
		t.Fatalf("dynamic imports = %+v", parsed.Imports)
	}
}
