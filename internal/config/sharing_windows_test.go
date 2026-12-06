//go:build windows

package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// TestLoadRepoClassifiesAWindowsSharingBarrier exercises the actual Windows
// file-sharing failure that watcher recovery must treat as transient.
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
	defer func() {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}()

	for repetition := 1; repetition <= 3; repetition++ {
		for iteration := 1; iteration <= 20; iteration++ {
			_, err = LoadRepo(root)
			if !errors.Is(err, ErrRepoConfigBusy) {
				t.Fatalf("repetition %d iteration %d: LoadRepo error = %v, want ErrRepoConfigBusy", repetition, iteration, err)
			}
		}
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	h = 0

	cfg, err := LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo after releasing .codegraphignore: %v", err)
	}
	if len(cfg.Exclude) != 1 || cfg.Exclude[0] != "ignored-generated/**" {
		t.Fatalf("LoadRepo after release exclude = %v, want [ignored-generated/**]", cfg.Exclude)
	}
}
