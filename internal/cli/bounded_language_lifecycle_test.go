//go:build cgo

package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/isink17/codegraph/internal/indexer"
	"github.com/isink17/codegraph/internal/store"
)

func TestBoundedLanguageFreshIncrementalAndDeadCodeLifecycle(t *testing.T) {
	cases := []struct {
		language, name, source string
	}{
		{"vue", "App.vue", `<script>export function unused(){}</script><template><div/></template>`},
		{"astro", "Page.astro", "---\nexport function unused(){}\n---\n<div/>"},
		{"bash", "script.sh", "function unused() { :; }\n"},
		{"objc", "Example.m", "@interface Example\n@end\n@implementation Example\n- (void)run { helper(); }\n@end\nvoid helper(void) {}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.language, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			path := filepath.Join(root, tc.name)
			if err := os.WriteFile(path, []byte(tc.source), 0o600); err != nil {
				t.Fatal(err)
			}
			open := func(path string) (*store.Store, int64, *indexer.Indexer) {
				s, err := store.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				repo, err := s.UpsertRepo(ctx, root)
				if err != nil {
					s.Close()
					t.Fatal(err)
				}
				return s, repo.ID, indexer.New(s, newDefaultRegistry(), nil)
			}
			inc, repoID, idx := open(filepath.Join(t.TempDir(), "inc.sqlite"))
			defer inc.Close()
			if _, err := idx.Index(ctx, indexer.Options{RepoRoot: root}); err != nil {
				t.Fatal(err)
			}
			if _, err := inc.FindDeadCode(ctx, repoID, 20, 0); err != nil {
				t.Fatalf("FindDeadCode: %v", err)
			}
			before, err := inc.SemanticGraph(ctx, repoID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.source+"\n// update\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := idx.Update(ctx, indexer.Options{RepoRoot: root}); err != nil {
				t.Fatal(err)
			}
			after, err := inc.SemanticGraph(ctx, repoID)
			if err != nil {
				t.Fatal(err)
			}
			fresh, freshID, freshIdx := open(filepath.Join(t.TempDir(), "fresh.sqlite"))
			defer fresh.Close()
			if _, err := freshIdx.Index(ctx, indexer.Options{RepoRoot: root}); err != nil {
				t.Fatal(err)
			}
			want, err := fresh.SemanticGraph(ctx, freshID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(after, want) {
				t.Fatalf("incremental graph differs from fresh for %s", tc.language)
			}
			if reflect.DeepEqual(before, after) {
				t.Fatalf("expected source update to be represented for %s", tc.language)
			}
		})
	}
}
