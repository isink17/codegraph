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
	var held windows.Handle
	var ignorePath string
	reads := make(chan error, 3)
	loadRepoConfig = func(root string) (config.RepoConfig, error) {
		if root == r.root && armed.CompareAndSwap(true, false) {
			cg160LogBarrier(t, ignorePath, held, "before watcher LoadRepo")
			var last error
			for iteration := range 20 {
				_, last = old(root)
				if iteration == 0 {
					cg160LogBarrier(t, ignorePath, held, "after watcher LoadRepo")
				}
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

	ignorePath = filepath.Join(r.root, ".codegraphignore")
	for repetition := 1; repetition <= 3; repetition++ {
		h, err := windows.CreateFile(
			windows.StringToUTF16Ptr(ignorePath), windows.GENERIC_READ, 0, nil,
			windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0,
		)
		if err != nil {
			t.Fatal(err)
		}
		held = h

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
		held = 0
		if repetition == 1 {
			cg160LogBarrier(t, ignorePath, 0, "after barrier release")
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

func cg160LogBarrier(t *testing.T, path string, held windows.Handle, stage string) {
	t.Helper()
	absPath, absErr := filepath.Abs(path)
	heldInfo := "held_handle_valid=false"
	if held != 0 {
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(held, &info); err == nil {
			finalPath := make([]uint16, 32768)
			n, pathErr := windows.GetFinalPathNameByHandle(held, &finalPath[0], uint32(len(finalPath)), 0)
			resolved := ""
			if pathErr == nil {
				resolved = windows.UTF16ToString(finalPath[:n])
			}
			heldInfo = fmt.Sprintf(
				"held_handle_valid=true held_volume=%08x held_file_id=%08x%08x held_final=%q held_path_error=%v held_access=GENERIC_READ held_share=0 held_disposition=OPEN_EXISTING held_flags=FILE_ATTRIBUTE_NORMAL",
				info.VolumeSerialNumber,
				info.FileIndexHigh,
				info.FileIndexLow,
				resolved,
				pathErr,
			)
		} else {
			heldInfo = fmt.Sprintf("held_handle_valid=false held_error=%T:%v", err, err)
		}
	}
	probe, probeErr := windows.CreateFile(
		windows.StringToUTF16Ptr(absPath),
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	probeOpened := probeErr == nil
	probeInfo := ""
	probeRead := false
	if probeOpened {
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(probe, &info); err == nil {
			finalPath := make([]uint16, 32768)
			n, pathErr := windows.GetFinalPathNameByHandle(probe, &finalPath[0], uint32(len(finalPath)), 0)
			resolved := ""
			if pathErr == nil {
				resolved = windows.UTF16ToString(finalPath[:n])
			}
			probeInfo = fmt.Sprintf(
				"probe_volume=%08x probe_file_id=%08x%08x probe_final=%q probe_path_error=%v",
				info.VolumeSerialNumber,
				info.FileIndexHigh,
				info.FileIndexLow,
				resolved,
				pathErr,
			)
		}
		var data [1]byte
		var n uint32
		probeRead = windows.ReadFile(probe, data[:], &n, nil) == nil
		_ = windows.CloseHandle(probe)
	}
	var errno windows.Errno
	code := uint32(0)
	if errors.As(probeErr, &errno) {
		code = uint32(errno)
	}
	t.Logf(
		"CG160 native barrier time_utc=%s pid=%d log_tid=%d stage=%s requested=%q absolute=%q absolute_error=%v %s probe_open=%t probe_error=%T:%v probe_code=0x%08x probe_access=GENERIC_READ probe_share=FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE probe_disposition=OPEN_EXISTING probe_flags=FILE_ATTRIBUTE_NORMAL probe_read=%t %s",
		time.Now().UTC().Format(time.RFC3339Nano),
		os.Getpid(),
		windows.GetCurrentThreadId(),
		stage,
		path,
		absPath,
		absErr,
		heldInfo,
		probeOpened,
		probeErr,
		probeErr,
		code,
		probeRead,
		probeInfo,
	)
}
