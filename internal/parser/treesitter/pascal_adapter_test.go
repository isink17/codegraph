//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestPascalAdapterExtractsBoundedEvidence(t *testing.T) {
	source := `unit Sample;
interface
uses SysUtils;
type
  TKind = (one, two);
  TThing = class
    procedure Run;
  end;
procedure TThing.Run;
begin
  WriteLn('ok');
end;
implementation
end.`
	parsed, err := NewPascal().Parse(context.Background(), "sample.pas", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TKind", "TThing", "Run"} {
		found := false
		for _, symbol := range parsed.Symbols {
			if symbol.Name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing Pascal symbol %q: %+v", want, parsed.Symbols)
		}
	}
	if len(parsed.References) == 0 {
		t.Fatal("expected uses/call references")
	}
	if len(parsed.Imports) != 1 || parsed.Imports[0] != "SysUtils" {
		t.Fatalf("imports = %#v, want [SysUtils]", parsed.Imports)
	}
}

func TestPascalAdapterDoesNotInventDynamicCalls(t *testing.T) {
	parsed, err := NewPascal().Parse(context.Background(), "sample.pas", []byte("begin\n  Obj.ProcVar();\nend."))
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range parsed.References {
		if ref.Kind == "call" && ref.Name == "ProcVar" {
			t.Fatal("dynamic call was treated as proven evidence")
		}
	}
}
