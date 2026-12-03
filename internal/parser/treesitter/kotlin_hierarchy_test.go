//go:build cgo

package treesitter

import (
	"context"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
)

func TestKotlinHierarchyEvidenceIsDirectAndBounded(t *testing.T) {
	src := []byte(`package demo
class RealCall : Call { override fun execute() = ResponseImpl() }
class Generic<T> : Base<T>
class Delegated : Call by factory()
class Broken :
`)
	p, err := NewKotlin().Parse(context.Background(), "Call.kt", src)
	if err != nil {
		t.Fatal(err)
	}
	var got []graph.Edge
	var overrides []graph.Edge
	for _, edge := range p.Edges {
		if edge.Kind == graph.KotlinTypeHierarchyEdgeKind {
			got = append(got, edge)
		}
		if edge.Kind == graph.KotlinMethodOverrideEdgeKind {
			overrides = append(overrides, edge)
		}
	}
	if len(got) != 1 {
		t.Fatalf("hierarchy edge count = %d, want only direct same-line RealCall edge", len(got))
	}
	if got[0].DstName != "Call" || got[0].Line != 2 || got[0].Col != 18 {
		t.Fatalf("same-line hierarchy edge = %#v, want Call at (2,18)", got[0])
	}
	for _, edge := range got {
		if edge.Evidence != "kotlin:source_hierarchy" {
			t.Fatalf("hierarchy evidence = %#v", edge)
		}
		if edge.DstName == "Call" && edge.Col == 0 {
			t.Fatalf("same-line hierarchy evidence = %#v, want source column", edge)
		}
	}
	if len(overrides) != 1 || overrides[0].DstName != "execute" {
		t.Fatalf("override edges = %#v", overrides)
	}
}
