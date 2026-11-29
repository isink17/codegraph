package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/isink17/codegraph/internal/config"
	"github.com/isink17/codegraph/internal/indexer"
	"github.com/isink17/codegraph/internal/parser"
	goparser "github.com/isink17/codegraph/internal/parser/golang"
	"github.com/isink17/codegraph/internal/store"
)

// A flush that is first to read a config caught mid-write recovers like an
// event that read it: the watcher waits for a valid config instead of stopping.
func TestWatcherRetriesMalformedConfigSeenByFlush(t *testing.T) {
	shortRetries(t)
	var breakConfig atomic.Bool
	var cfgPath string
	updateHook = func(indexer.Options) error {
		if breakConfig.CompareAndSwap(true, false) {
			if err := os.WriteFile(cfgPath, []byte(`{"exclude":`), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	t.Cleanup(func() { updateHook = nil })
	r := startLiveRepo(t, map[string]string{"main.go": "package main\n", "skip/s.go": goFile})
	cfgPath = filepath.Join(r.root, ".codegraph", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	r.waitState(t, StateWatching)
	breakConfig.Store(true)
	writeFile(t, filepath.Join(r.root, "new.go"), goFile)
	st := r.waitState(t, StateRecovering)
	if st.LastTransient != "config_invalid" {
		t.Fatalf("LastTransient = %q, want config_invalid", st.LastTransient)
	}
	if f := r.freshness(t); !slices.Contains(f.Reasons, "reconcile_pending") {
		t.Fatalf("freshness during config recovery: %+v", f)
	}
	writeFile(t, cfgPath, `{"exclude":["skip/**"]}`)
	r.waitLive(t, "queued file indexed under the new config", func(p []string) bool {
		return slices.Equal(p, []string{"main.go", "new.go"})
	})
	r.waitState(t, StateWatching)
}

func TestWatcherStartupRetriesBusyConfigBeforeReady(t *testing.T) {
	shortRetries(t)
	old := loadRepoConfig
	var reads atomic.Int32
	loadRepoConfig = func(root string) (config.RepoConfig, error) {
		if reads.Add(1) <= 5 {
			return config.RepoConfig{}, fmt.Errorf("test busy: %w", config.ErrRepoConfigBusy)
		}
		return old(root)
	}
	t.Cleanup(func() { loadRepoConfig = old })
	r := startLiveRepo(t, map[string]string{"main.go": "package main\n"})
	if got := reads.Load(); got != 6 {
		t.Fatalf("config reads = %d, want six including the successful read", got)
	}
	if st := r.w.Stats(); st.State != StateWatching {
		t.Fatalf("startup state = %q, want watching", st.State)
	}
}

func TestWatcherStartupBusyConfigHonorsCancellation(t *testing.T) {
	shortRetries(t)
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "main.go"), "package main\n")
	s, err := store.Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	idx := indexer.New(s, parser.NewRegistry(goparser.New()), nil)
	if _, err := idx.Index(context.Background(), indexer.Options{RepoRoot: root}); err != nil {
		t.Fatal(err)
	}
	repo, err := s.UpsertRepo(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	old := loadRepoConfig
	var reads atomic.Int32
	loadRepoConfig = func(string) (config.RepoConfig, error) {
		reads.Add(1)
		return config.RepoConfig{}, config.ErrRepoConfigBusy
	}
	t.Cleanup(func() { loadRepoConfig = old })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(s, idx).RunWithReady(ctx, root, repo.ID, time.Hour, func() {}) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("startup cancellation error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("startup retry did not respond to cancellation")
	}
	if got := reads.Load(); got >= 6 {
		t.Fatalf("config reads = %d after cancellation, want fewer than six", got)
	}
}

// Retries are spent by scheduled recovery attempts, not by the burst of events
// a single slow write raises.
func TestWatcherConfigRetriesCountAttemptsNotEvents(t *testing.T) {
	base, maxDelay := retryBaseDelay, retryMaxDelay
	retryBaseDelay, retryMaxDelay = 100*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { retryBaseDelay, retryMaxDelay = base, maxDelay })
	r := startLiveRepo(t, map[string]string{"main.go": "package main\n", "skip/s.go": goFile})
	cfgPath := filepath.Join(r.root, ".codegraph", "config.json")
	for i := range 2 * maxConfigRetries {
		writeFile(t, cfgPath, `{"exclude":`+strings.Repeat(" ", i))
		time.Sleep(5 * time.Millisecond)
	}
	r.waitState(t, StateRecovering)
	writeFile(t, cfgPath, `{"exclude":["skip/**"]}`)
	r.waitLive(t, "excluded file retired", func(p []string) bool { return slices.Equal(p, []string{"main.go"}) })
	r.waitState(t, StateWatching)
}

// Valid JSON the config cannot hold is not a write in progress: the watcher
// stops at once instead of retrying.
func TestWatcherStopsAtOnceOnInvalidConfigValue(t *testing.T) {
	shortRetries(t)
	r := startLiveRepo(t, map[string]string{"main.go": "package main\n"})
	cfgDir := filepath.Join(r.root, ".codegraph")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Renamed into place so no reader sees the file half-written, which would
	// rightly be retried as malformed JSON.
	tmp, err := os.CreateTemp(cfgDir, "config-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmp.WriteString(`{"exclude": 5}`); err != nil {
		t.Fatal(err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(cfgDir, "config.json")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-r.done:
		r.done <- err
		// The config reload and the indexer's own read of the config can each
		// see the value first; either way the cause is the rejected field.
		typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err)
		if !ok || typeErr.Struct != "RepoConfig" || typeErr.Field != "exclude" {
			t.Fatalf("err = %v, want the invalid exclude value", err)
		}
		// On Windows a read can meet the rename still in flight and is retried
		// as config_busy; the invalid value itself is never retried.
		if st := r.w.Stats(); st.TransientErrors != 0 && st.LastTransient != "config_busy" {
			t.Fatalf("invalid config value was retried: %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("watcher kept running on an invalid config: %+v", r.w.Stats())
	}
}

// A full scan by another process completes while this watcher still cannot
// register its tree. The scan covers what changed before it, not what the
// unregistered watcher keeps missing, so freshness must not read consistent.
func TestDegradedWatcherKeepsReconcilePendingAcrossExternalScan(t *testing.T) {
	var failing atomic.Bool
	addWatchHook = func(path string) error {
		if failing.Load() && strings.Contains(path, "newdir") {
			return fmt.Errorf("add watch %s: %w", path, syscall.ENOSPC)
		}
		return nil
	}
	t.Cleanup(func() { addWatchHook = nil })
	base, maxDelay := retryBaseDelay, retryMaxDelay
	retryBaseDelay, retryMaxDelay = 50*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { retryBaseDelay, retryMaxDelay = base, maxDelay })
	r := startLiveRepo(t, map[string]string{"main.go": "package main\n"})
	failing.Store(true)
	writeFile(t, filepath.Join(r.root, "newdir", "a.go"), goFile)
	r.waitState(t, StateRecovering)

	other, err := store.Open(r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	// The degraded watcher keeps writing its marker and may hold the writer
	// lock for its own pass; a scan that loses either race is simply run again,
	// as a user would.
	otherIdx := indexer.New(other, parser.NewRegistry(goparser.New()), nil)
	for attempt := 1; ; attempt++ {
		_, err := otherIdx.Update(context.Background(), indexer.Options{RepoRoot: r.root})
		if err == nil {
			break
		}
		if !store.IsBusy(err) && !errors.Is(err, store.ErrScanActive) || attempt == 50 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-r.done:
		r.done <- err
		t.Fatalf("watcher stopped during the external scan: %v", err)
	default:
	}
	if st := r.w.Stats(); st.State != StateRecovering {
		t.Fatalf("watcher recovered during the test: %+v", st)
	}
	reader, err := store.Open(r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	f, err := reader.FreshnessStatus(context.Background(), r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if f.Verdict == "consistent_with_last_scan" || !slices.Contains(f.Reasons, "reconcile_pending") {
		t.Fatalf("degraded watcher read as consistent after an external scan: verdict %s reasons %v", f.Verdict, f.Reasons)
	}

	failing.Store(false)
	r.waitState(t, StateWatching)
	f, err = reader.FreshnessStatus(context.Background(), r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(f.Reasons, "reconcile_pending") {
		t.Fatalf("reconcile_pending after the watcher recovered: %v", f.Reasons)
	}
}
