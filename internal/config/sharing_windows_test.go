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

	h, err := windows.CreateFile(
		windows.StringToUTF16Ptr(path),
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
	defer windows.CloseHandle(h)

	for repetition := 1; repetition <= 3; repetition++ {
		for iteration := 1; iteration <= 20; iteration++ {
			_, err = LoadRepo(root)
			if !errors.Is(err, ErrRepoConfigBusy) {
				t.Fatalf("repetition %d iteration %d: LoadRepo error = %v, want ErrRepoConfigBusy", repetition, iteration, err)
			}
		}
	}
}
