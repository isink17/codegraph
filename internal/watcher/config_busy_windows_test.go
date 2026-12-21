//go:build windows

package watcher

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/isink17/codegraph/internal/config"
)

// A config read that meets a rename still in flight fails with a sharing
// violation on Windows. The watcher retries it and then applies the new
// config, instead of stopping.
func TestConfigReloadRetriesSharingViolation(t *testing.T) {
	shortRetries(t)
	var busy atomic.Int32
	old := loadRepoConfig
	loadRepoConfig = func(root string) (config.RepoConfig, error) {
		if busy.Add(1) == 1 {
			return config.RepoConfig{}, &fs.PathError{Op: "open", Path: filepath.Join(root, ".codegraph", "config.json"), Err: windows.ERROR_SHARING_VIOLATION}
		}
		return old(root)
	}
	t.Cleanup(func() { loadRepoConfig = old })
	r := startLiveRepo(t, map[string]string{"main.go": "package main\n", "gen/g.go": goFile})
	writeConfigAtomically(t, r.root, `{"exclude": ["gen/**"]}`)
	r.waitLive(t, "excluded file retired after the retried reload", func(p []string) bool {
		return !slices.Contains(p, "gen/g.go")
	})
	if n := busy.Load(); n < 2 {
		t.Fatalf("config read %d times, want the sharing violation retried", n)
	}
	r.waitState(t, StateWatching)
}

func TestConfigReloadRecoversFromRealIgnoreSharingBarrier(t *testing.T) {
	shortRetries(t)
	r := startLiveRepo(t, map[string]string{
		"main.go":              "package main\n",
		"generated/visible.go": goFile,
		".codegraphignore":     "ignored/**\n",
	})
	r.waitState(t, StateWatching)

	old := loadRepoConfig
	var armed atomic.Bool
	reads := make(chan error, 3)
	loadRepoConfig = func(root string) (config.RepoConfig, error) {
		if root == r.root && armed.CompareAndSwap(true, false) {
			var last error
			for range 20 {
				_, last = old(root)
				if !errors.Is(last, config.ErrRepoConfigBusy) || !errors.Is(last, windows.ERROR_SHARING_VIOLATION) {
					reads <- fmt.Errorf("LoadRepo error = %v, want real Windows sharing violation", last)
					return config.RepoConfig{}, last
				}
			}
			reads <- last
			return config.RepoConfig{}, last
		}
		return old(root)
	}
	t.Cleanup(func() { loadRepoConfig = old })

	ignorePath := filepath.Join(r.root, ".codegraphignore")
	for repetition := 1; repetition <= 3; repetition++ {
		h, err := windows.CreateFile(
			windows.StringToUTF16Ptr(ignorePath), windows.GENERIC_READ, 0, nil,
			windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0,
		)
		if err != nil {
			t.Fatal(err)
		}

		tmp := filepath.Join(r.root, ".codegraphignore.next")
		if err := os.WriteFile(tmp, []byte("generated/**\n"), 0o644); err != nil {
			_ = windows.CloseHandle(h)
			t.Fatal(err)
		}
		if err := os.Rename(tmp, ignorePath); err == nil || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			_ = windows.CloseHandle(h)
			t.Fatalf("rename over exclusively opened .codegraphignore error = %v, want a Windows sharing or delete-access denial", err)
		}

		armed.Store(true)
		writeConfigAtomically(t, r.root, `{}`)
		select {
		case err := <-reads:
			if !errors.Is(err, config.ErrRepoConfigBusy) || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				_ = windows.CloseHandle(h)
				t.Fatalf("repetition %d real LoadRepo classification = %v", repetition, err)
			}
		case <-time.After(5 * time.Second):
			_ = windows.CloseHandle(h)
			t.Fatalf("repetition %d reload barrier was not reached", repetition)
		}
		r.waitState(t, StateRecovering)
		if f := r.freshness(t); !slices.Contains(f.Reasons, "reconcile_pending") {
			_ = windows.CloseHandle(h)
			t.Fatalf("repetition %d freshness during blocked reload: %+v", repetition, f)
		}
		if err := windows.CloseHandle(h); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, ignorePath); err != nil {
			t.Fatalf("repetition %d replace .codegraphignore after release: %v", repetition, err)
		}
		r.waitLive(t, "ignore replacement flush", func(paths []string) bool {
			return slices.Equal(paths, []string{".codegraphignore", "main.go"})
		})
		r.waitState(t, StateWatching)
		f := r.freshness(t)
		if slices.Contains(f.Reasons, "reconcile_pending") {
			t.Fatalf("repetition %d freshness remained pending after recovery: %+v", repetition, f)
		}
	}
}
