//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestVBNetAdapterExtractsBoundedEvidence(t *testing.T) {
	source := `Imports System.Text
Namespace Demo
  Public Class Worker
    Public Sub Run()
      Console.WriteLine("ok")
    End Sub
  End Class
End Namespace`
	parsed, err := NewVBNet().Parse(context.Background(), "worker.vb", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("parsed = %+v", parsed)
	if len(parsed.Symbols) < 1 || len(parsed.References) < 1 {
		t.Fatalf("parsed = %+v", parsed)
	}
	if got := NewVBNet().Profile(); got.ID != "treesitter:vbnet:v1" || got.EmitsCallEdges {
		t.Fatalf("profile = %+v", got)
	}
}
