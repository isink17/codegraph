//go:build windows

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// TestLoadRepoClassifiesAWindowsSharingBarrier exercises three independent
// Windows file-sharing failures and the recovery after each handle release.
func TestLoadRepoClassifiesAWindowsSharingBarrier(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Dir(RepoConfigPath(root))
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := RepoConfigPath(root)
	if err := os.WriteFile(path, []byte(`{"exclude":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ignorePath := filepath.Join(root, ignoreFileName)
	if err := os.WriteFile(ignorePath, []byte("ignored-generated/**\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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
			windows.StringToUTF16Ptr(ignorePath),
			windows.GENERIC_READ,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = windows.CloseHandle(h) })
		handleID, handlePath, err := nativeHandleIdentity(h)
		if err != nil {
			_ = windows.CloseHandle(h)
			t.Fatal(err)
		}
		if baseline.identity != handleID || baseline.finalPath != handlePath {
			_ = windows.CloseHandle(h)
			t.Fatalf("repetition %d physical file changed: baseline=%+v held_id=%s held_path=%q", repetition, baseline, handleID, handlePath)
		}
		for iteration := 1; iteration <= 20; iteration++ {
			if repetition == 1 && iteration == 1 {
				assertExclusiveReadBlocked(t, ignorePath, h, handleID, handlePath, "before LoadRepo")
			}
			_, err = LoadRepo(root)
			if repetition == 1 && iteration == 1 {
				assertExclusiveReadBlocked(t, ignorePath, h, handleID, handlePath, "after LoadRepo")
			}
			if !errors.Is(err, ErrRepoConfigBusy) {
				_ = windows.CloseHandle(h)
				t.Fatalf("repetition %d iteration %d: LoadRepo error = %v, want ErrRepoConfigBusy", repetition, iteration, err)
			}
		}
		if err := windows.CloseHandle(h); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadRepo(root)
		if err != nil {
			t.Fatalf("repetition %d LoadRepo after releasing .codegraphignore: %v", repetition, err)
		}
		if len(cfg.Exclude) != 1 || cfg.Exclude[0] != "ignored-generated/**" {
			t.Fatalf("repetition %d LoadRepo after release exclude = %v, want [ignored-generated/**]", repetition, cfg.Exclude)
		}
	}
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

func assertExclusiveReadBlocked(t *testing.T, path string, h windows.Handle, wantID, wantFinalPath, stage string) {
	t.Helper()
	obs := observeNativeRead(path)
	gotID, gotFinalPath, handleErr := nativeHandleIdentity(h)
	t.Logf("CG160 %s: requested=%q held_final=%q held_id=%s held_handle_alive=true held_access=GENERIC_READ held_share=0 held_disposition=OPEN_EXISTING held_flags=FILE_ATTRIBUTE_NORMAL handle_error=%v native_open=%v native_final=%q native_id=%s native_open_error=%s native_open_code=0x%08x native_read_ok=%v native_read_error=%s native_read_code=0x%08x same_file=%v", stage, obs.path, gotFinalPath, gotID, handleErr, obs.opened, obs.finalPath, obs.identity, obs.openErr, obs.openCode, obs.readOK, obs.readErr, obs.readCode, obs.opened && obs.identity == wantID)
	if handleErr != nil || gotID != wantID || gotFinalPath != wantFinalPath {
		t.Fatalf("%s: held handle identity/path changed", stage)
	}
	if obs.opened || obs.readOK {
		t.Fatalf("%s: independent native read reached the held physical file (opened=%v read_ok=%v id=%s)", stage, obs.opened, obs.readOK, obs.identity)
	}
	if obs.openCode != uint32(windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("%s: independent native open error code = 0x%08x, want ERROR_SHARING_VIOLATION (32): %s", stage, obs.openCode, obs.openErr)
	}
}
