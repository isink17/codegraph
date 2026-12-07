package indexer

import (
	"testing"

	"github.com/isink17/codegraph/internal/graph"
)

func TestScanChangesUnifiesNewAndRemovedNames(t *testing.T) {
	c := newScanChanges(true)
	c.addParsed("a.go", graph.ParsedFile{Symbols: []graph.Symbol{{Name: "New", QualifiedName: "pkg.New"}}})
	c.addRemovedNames([]string{"Old", "pkg.New"})
	paths, names := c.pathsAndNames()
	if len(paths) != 1 || paths[0] != "a.go" {
		t.Fatalf("paths=%v", paths)
	}
	got := map[string]bool{}
	for _, name := range names {
		got[name] = true
	}
	if len(got) != 3 || !got["New"] || !got["pkg.New"] || !got["Old"] {
		t.Fatalf("names=%v", names)
	}
}
