package indexer

import (
	"context"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/store"
)

// scanChanges is the pass-1 to pass-2 handoff. Keeping the invalidation facts
// together makes it explicit which writes can require relationship rework.
type scanChanges struct {
	changedPaths       map[string]struct{}
	changedNames       map[string]struct{}
	removedNames       map[string]struct{}
	incrementalResolve bool
}

func newScanChanges(incrementalResolve bool) scanChanges {
	return scanChanges{
		changedPaths:       make(map[string]struct{}, 64),
		changedNames:       make(map[string]struct{}, 256),
		removedNames:       make(map[string]struct{}, 64),
		incrementalResolve: incrementalResolve,
	}
}

func (c *scanChanges) addParsed(path string, parsed graph.ParsedFile) {
	c.changedPaths[path] = struct{}{}
	// Keep old and new names together: either side can change edge uniqueness.
	for _, sym := range parsed.Symbols {
		if sym.Name == "" {
			continue
		}
		c.changedNames[sym.Name] = struct{}{}
		if sym.QualifiedName != "" {
			c.changedNames[sym.QualifiedName] = struct{}{}
		}
	}
	for _, fact := range parsed.Scope.Imports {
		// Scope-only files still invalidate bindings without declaring symbols.
		if name := scopeEvidenceInvalidationName(fact); name != "" {
			c.changedNames[name] = struct{}{}
		}
	}
	if name := parsed.Scope.JVMFacade.Class; name != "" {
		c.changedNames[name] = struct{}{}
	}
}

func (c *scanChanges) addRemovedPaths(paths []string) {
	for _, path := range paths {
		c.changedPaths[path] = struct{}{}
	}
}

func (c *scanChanges) collectRemovedNames(ctx context.Context, s *store.Store, repoID int64, paths []string) error {
	if !c.incrementalResolve || len(paths) == 0 {
		return nil
	}
	names, err := s.PreviousSymbolNamesForPaths(ctx, repoID, paths)
	if err != nil {
		return err
	}
	for _, name := range names {
		c.removedNames[name] = struct{}{}
	}
	return nil
}

func (c *scanChanges) addRemovedNames(names []string) {
	for _, name := range names {
		c.removedNames[name] = struct{}{}
	}
}

func (c *scanChanges) pathsAndNames() ([]string, []string) {
	paths := c.paths()
	return paths, c.names()
}

func (c *scanChanges) paths() []string {
	paths := make([]string, 0, len(c.changedPaths))
	for path := range c.changedPaths {
		paths = append(paths, path)
	}
	return paths
}

func (c *scanChanges) names() []string {
	names := make([]string, 0, len(c.changedNames)+len(c.removedNames))
	for name := range c.changedNames {
		names = append(names, name)
	}
	for name := range c.removedNames {
		if _, present := c.changedNames[name]; !present {
			names = append(names, name)
		}
	}
	return names
}
