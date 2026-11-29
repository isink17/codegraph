//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestCOBOLAdapterExtractsExplicitEvidence(t *testing.T) {
	source := `       identification division.
       program-id. sample.
       procedure division.
       copy COMMON.
       perform MAIN-PARA.
       call "FIXED-PROGRAM".
       MAIN-PARA.
           stop run.
`
	parsed, err := NewCOBOL().Parse(context.Background(), "sample.cob", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Imports) != 1 || parsed.Imports[0] != "COMMON" {
		t.Fatalf("imports = %#v, want [COMMON]", parsed.Imports)
	}
	foundCall := false
	for _, ref := range parsed.References {
		if ref.Kind == "call" && ref.Name == "FIXED-PROGRAM" {
			foundCall = true
		}
	}
	if !foundCall {
		t.Fatalf("references = %+v, want literal CALL evidence", parsed.References)
	}
	foundParagraph := false
	for _, symbol := range parsed.Symbols {
		if symbol.Name == "MAIN-PARA" && symbol.Kind == "paragraph" {
			foundParagraph = true
		}
	}
	if !foundParagraph {
		t.Fatalf("symbols = %+v, want MAIN-PARA paragraph", parsed.Symbols)
	}
}
