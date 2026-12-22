//go:build windows

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func sharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func cg160Diag(stage, path string, rawErr, returnedErr error, f *os.File) {
	if os.Getenv("CODEGRAPH_CG160_DIAG") != "1" {
		return
	}
	if !strings.Contains(path, "TestLoadRepoClassifiesAWindowsSharingBarrier") && !strings.Contains(path, "TestConfigReloadRecoversFromRealIgnoreSharingBarrier") {
		return
	}
	absPath, absErr := filepath.Abs(path)
	fileInfo := "handle_valid=false"
	if f != nil {
		h := windows.Handle(f.Fd())
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err == nil {
			finalPath := make([]uint16, 32768)
			n, pathErr := windows.GetFinalPathNameByHandle(h, &finalPath[0], uint32(len(finalPath)), 0)
			resolved := ""
			if pathErr == nil {
				resolved = windows.UTF16ToString(finalPath[:n])
			}
			fileInfo = fmt.Sprintf("handle_valid=true volume=%08x file_id=%08x%08x final_path=%q final_path_error=%v", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, resolved, pathErr)
		} else {
			fileInfo = fmt.Sprintf("handle_valid=false handle_error=%T:%v", err, err)
		}
	}
	fmt.Fprintf(
		os.Stderr,
		"CG160 actual-open stage=%s requested=%q absolute=%q absolute_error=%v go_open_flags=O_RDONLY go_access=GENERIC_READ go_share=FILE_SHARE_READ|FILE_SHARE_WRITE go_disposition=OPEN_EXISTING raw=%s returned=%s raw_is_not_exist=%t raw_is_busy=%t raw_is_sharing=%t returned_is_not_exist=%t returned_is_busy=%t returned_is_sharing=%t file=%s\n",
		stage,
		path,
		absPath,
		absErr,
		cg160Err(rawErr),
		cg160Err(returnedErr),
		errors.Is(rawErr, os.ErrNotExist),
		errors.Is(rawErr, ErrRepoConfigBusy),
		errors.Is(rawErr, windows.ERROR_SHARING_VIOLATION),
		errors.Is(returnedErr, os.ErrNotExist),
		errors.Is(returnedErr, ErrRepoConfigBusy),
		errors.Is(returnedErr, windows.ERROR_SHARING_VIOLATION),
		fileInfo,
	)
}

func cg160Err(err error) string {
	if err == nil {
		return "<nil>"
	}
	chain := make([]string, 0, 3)
	for current := err; current != nil; current = errors.Unwrap(current) {
		chain = append(chain, fmt.Sprintf("%T:%v", current, current))
	}
	var errno windows.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("%s errno=0x%08x", strings.Join(chain, " -> "), uint32(errno))
	}
	return strings.Join(chain, " -> ")
}
