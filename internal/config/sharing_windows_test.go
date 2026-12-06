//go:build windows

package config

import (
	"errors"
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
			_, err = LoadRepo(root)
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
