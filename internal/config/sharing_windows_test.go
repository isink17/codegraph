//go:build windows

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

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

	for repetition := 1; repetition <= 3; repetition++ {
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
		for iteration := 1; iteration <= 20; iteration++ {
			if repetition == 1 && iteration == 1 {
				cg160LogBarrier(t, ignorePath, h, "before LoadRepo")
			}
			_, err = LoadRepo(root)
			if repetition == 1 && iteration == 1 {
				cg160LogBarrier(t, ignorePath, h, "after LoadRepo")
			}
			if !errors.Is(err, ErrRepoConfigBusy) {
				_ = windows.CloseHandle(h)
				t.Fatalf("repetition %d iteration %d: LoadRepo error = %v, want ErrRepoConfigBusy", repetition, iteration, err)
			}
		}
		if err := windows.CloseHandle(h); err != nil {
			t.Fatal(err)
		}
		if repetition == 1 {
			cg160LogBarrier(t, ignorePath, 0, "after barrier release")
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
