//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestRAdapterExtractsNamedFunctionsAndCalls(t *testing.T) {
	parsed, err := NewR().Parse(context.Background(), "main.R", []byte(`helper <- function(x) x + 1
run <- function() helper(1)
dynamic <- function(name) do.call(name, list())
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 3 {
		t.Fatalf("symbols = %+v, want three named functions", parsed.Symbols)
	}
	foundHelper := false
	for _, ref := range parsed.References {
		foundHelper = foundHelper || ref.Name == "helper"
	}
	if !foundHelper {
		t.Fatalf("references = %+v, want helper call", parsed.References)
	}
}

func TestRAdapterProfileAndRouting(t *testing.T) {
	a := NewR()
	if !a.Supports("main.R") || !a.Supports("main.r") || a.Supports("main.rs") {
		t.Fatal("R extension routing incorrect")
	}
	if p := a.Profile(); p.ID != "treesitter:r:v1" || p.EmitsCallEdges || p.SemanticEpoch != 1 {
		t.Fatalf("profile = %+v", p)
	}
}
