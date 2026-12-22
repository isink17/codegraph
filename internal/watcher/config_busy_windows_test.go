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
	t.Cleanup(func() {
		t.Logf("CG160 watcher body exit: failed=%v state=%+v", t.Failed(), r.w.Stats())
	})
	r.waitState(t, StateWatching)

	old := loadRepoConfig
	var armed atomic.Bool
	reads := make(chan sharingBarrierRead, 3)
	var ignorePath string
	var held windows.Handle
	loadRepoConfig = func(root string) (config.RepoConfig, error) {
		if root == r.root && armed.CompareAndSwap(true, false) {
			before := observeNativeRead(ignorePath)
			heldID, heldPath, heldErr := nativeHandleIdentity(held)
			var loadErr error
			var after nativeReadObservation
			for iteration := range 20 {
				_, loadErr = old(root)
				if iteration == 0 {
					after = observeNativeRead(ignorePath)
				}
				if !errors.Is(loadErr, config.ErrRepoConfigBusy) || !errors.Is(loadErr, windows.ERROR_SHARING_VIOLATION) {
					reads <- sharingBarrierRead{before: before, after: after, heldID: heldID, heldPath: heldPath, heldErr: heldErr, loadErr: loadErr}
					return config.RepoConfig{}, loadErr
				}
			}
			reads <- sharingBarrierRead{before: before, after: after, heldID: heldID, heldPath: heldPath, heldErr: heldErr, loadErr: loadErr}
			return config.RepoConfig{}, loadErr
		}
		return old(root)
	}
	t.Cleanup(func() { loadRepoConfig = old })

	ignorePath = filepath.Join(r.root, ".codegraphignore")
	ignorePath, err := filepath.Abs(ignorePath)
	if err != nil {
		t.Fatal(err)
	}
	for repetition := 1; repetition <= 3; repetition++ {
		baseline := observeNativeRead(ignorePath)
		if !baseline.opened || !baseline.readOK {
			t.Fatalf("repetition %d baseline native read failed: %+v", repetition, baseline)
		}
		h, err := windows.CreateFile(
			windows.StringToUTF16Ptr(ignorePath), windows.GENERIC_READ, 0, nil,
			windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0,
		)
		if err != nil {
			t.Fatal(err)
		}
		held = h
		t.Cleanup(func() { _ = windows.CloseHandle(h) })
		heldID, heldPath, err := nativeHandleIdentity(h)
		if err != nil {
			_ = windows.CloseHandle(h)
			t.Fatal(err)
		}
		if baseline.identity != heldID || baseline.finalPath != heldPath {
			_ = windows.CloseHandle(h)
			t.Fatalf("repetition %d physical file changed: baseline=%+v held_id=%s held_path=%q", repetition, baseline, heldID, heldPath)
		}
		if repetition == 1 {
			assertShareBarrier(t, "before watcher LoadRepo", observeNativeRead(ignorePath), heldID, heldPath)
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
		case observation := <-reads:
			t.Logf("CG160 watcher LoadRepo error=%v held_id=%s held_final=%q handle_error=%v", observation.loadErr, observation.heldID, observation.heldPath, observation.heldErr)
			assertShareBarrier(t, "immediately before watcher LoadRepo", observation.before, observation.heldID, observation.heldPath)
			assertShareBarrier(t, "immediately after watcher LoadRepo", observation.after, observation.heldID, observation.heldPath)
			if !errors.Is(observation.loadErr, config.ErrRepoConfigBusy) || !errors.Is(observation.loadErr, windows.ERROR_SHARING_VIOLATION) {
				_ = windows.CloseHandle(h)
				t.Fatalf("repetition %d real LoadRepo classification = %v", repetition, observation.loadErr)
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

type sharingBarrierRead struct {
	before   nativeReadObservation
	after    nativeReadObservation
	heldID   string
	heldPath string
	heldErr  error
	loadErr  error
}

type nativeReadObservation struct {
	path      string
	finalPath string
	identity  string
	opened    bool
	readOK    bool
	openCode  uint32
	readCode  uint32
	openErr   string
	readErr   string
}

func observeNativeRead(path string) nativeReadObservation {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nativeReadObservation{path: path, openErr: err.Error()}
	}
	obs := nativeReadObservation{path: absPath}
	h, err := windows.CreateFile(
		windows.StringToUTF16Ptr(absPath), windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0,
	)
	if err != nil {
		obs.openCode, obs.openErr = nativeError(err)
		return obs
	}
	obs.opened = true
	obs.identity, obs.finalPath, err = nativeHandleIdentity(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		obs.readCode, obs.readErr = nativeError(err)
		return obs
	}
	var data [1]byte
	var read uint32
	if err := windows.ReadFile(h, data[:], &read, nil); err != nil {
		obs.readCode, obs.readErr = nativeError(err)
	} else {
		obs.readOK = true
	}
	if err := windows.CloseHandle(h); err != nil {
		obs.readCode, obs.readErr = nativeError(err)
	}
	return obs
}

func nativeHandleIdentity(h windows.Handle) (string, string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", "", err
	}
	path := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &path[0], uint32(len(path)), 0)
	if err != nil {
		return "", "", err
	}
	identity := fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	return identity, windows.UTF16ToString(path[:n]), nil
}

func nativeError(err error) (uint32, string) {
	var code windows.Errno
	if errors.As(err, &code) {
		return uint32(code), fmt.Sprintf("%T: %v", err, err)
	}
	return 0, fmt.Sprintf("%T: %v", err, err)
}

func assertShareBarrier(t *testing.T, stage string, obs nativeReadObservation, heldID, heldPath string) {
	t.Helper()
	readOK := obs.readOK
	t.Logf("CG160 %s: requested=%q held_final=%q held_id=%s held_handle_alive=true held_access=GENERIC_READ held_share=0 held_disposition=OPEN_EXISTING held_flags=FILE_ATTRIBUTE_NORMAL native_open=%v native_final=%q native_id=%s native_open_error=%s native_open_code=0x%08x native_read_ok=%v native_read_error=%s native_read_code=0x%08x same_file=%v", stage, obs.path, heldPath, heldID, obs.opened, obs.finalPath, obs.identity, obs.openErr, obs.openCode, readOK, obs.readErr, obs.readCode, obs.opened && obs.identity == heldID)
	if obs.opened || readOK {
		t.Fatalf("%s: independent native read reached held physical file (opened=%v read_ok=%v id=%s)", stage, obs.opened, readOK, obs.identity)
	}
	if obs.openCode != uint32(windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("%s: independent native open error code = 0x%08x, want ERROR_SHARING_VIOLATION (32): %s", stage, obs.openCode, obs.openErr)
	}
}
