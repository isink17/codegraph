package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

const payload = "cg160-open-repro-bytes\n"

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--child" {
		fmt.Printf("child pid=%d go=%s GODEBUG=%q\n", os.Getpid(), runtime.Version(), os.Getenv("GODEBUG"))
		attempts(os.Args[2], 0)
		return
	}

	base := os.Getenv("CG160_REPRO_DIR")
	root, err := os.MkdirTemp(base, "cg160-open-repro-")
	check(err)
	defer os.RemoveAll(root)
	path := filepath.Join(root, "barrier.txt")
	check(os.WriteFile(path, []byte(payload), 0o600))

	fmt.Printf("parent pid=%d go=%s goroot=%q GODEBUG=%q path=%q\n", os.Getpid(), runtime.Version(), runtime.GOROOT(), os.Getenv("GODEBUG"), path)
	fmt.Println("GOROOT-source-derived os.Open args: O_RDONLY|O_CLOEXEC -> GENERIC_READ, share READ|WRITE, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL|FILE_FLAG_BACKUP_SEMANTICS")
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	check(err)
	defer windows.CloseHandle(h)
	var heldInfo windows.ByHandleFileInformation
	check(windows.GetFileInformationByHandle(h, &heldInfo))
	reportIdentity("parent-held", h, "requested_access=GENERIC_READ share=0 disposition=OPEN_EXISTING flags=FILE_ATTRIBUTE_NORMAL")

	fmt.Println("same-process attempts while exclusive handle is live:")
	attempts(path, h)
	reportIdentity("parent-held-after-same-process", h, "held")

	fmt.Println("child-process attempts while parent retains exclusive handle:")
	cmd := exec.Command(os.Args[0], "--child", path)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	check(cmd.Run())
	reportIdentity("parent-held-after-child", h, "held")
}

func attempts(path string, held windows.Handle) {
	if held != 0 {
		reportIdentity("barrier-before-attempts", held, "held")
	}
	if f, err := os.Open(path); err != nil {
		fmt.Printf("os.Open error=%T:%v\n", err, err)
	} else {
		readFile("os.Open", f)
	}

	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		fmt.Printf("syscall.Open flags=O_RDONLY|O_CLOEXEC error=%T:%v\n", err, err)
	} else {
		f := os.NewFile(uintptr(fd), path)
		readFile("syscall.Open(flags=O_RDONLY|O_CLOEXEC)", f)
	}

	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_FLAG_BACKUP_SEMANTICS)
	openNative("CreateFileW(Go-equivalent args)", path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_EXISTING, flags)
	openNative("CreateFileW(previous probe args)", path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL)
	if held != 0 {
		reportIdentity("barrier-after-attempts", held, "held")
	}
}

func openNative(label, path string, access, share, disposition, flags uint32) {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), access, share, nil, disposition, flags, 0)
	fmt.Printf("%s args={access:0x%08x share:0x%08x disposition:0x%08x flags:0x%08x} result={handle:0x%x error:%T:%v}\n", label, access, share, disposition, flags, h, err, err)
	if err == nil {
		var info windows.ByHandleFileInformation
		infoErr := windows.GetFileInformationByHandle(h, &info)
		buf := make([]byte, len(payload))
		var n uint32
		readErr := windows.ReadFile(h, buf, &n, nil)
		fmt.Printf("%s handle=0x%x identity={volume:%08x file:%08x%08x info_error:%v} read_n=%d read=%q read_error=%T:%v\n", label, h, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, infoErr, n, string(buf[:min(int(n), len(buf))]), readErr, readErr)
		check(windows.CloseHandle(h))
	}
}

func readFile(label string, f *os.File) {
	defer f.Close()
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	infoErr := windows.GetFileInformationByHandle(h, &info)
	buf := make([]byte, len(payload))
	n, readErr := f.Read(buf)
	fmt.Printf("%s handle=0x%x identity={volume:%08x file:%08x%08x info_error:%v} read_n=%d read=%q read_error=%T:%v\n", label, h, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, infoErr, n, string(buf[:max(n, 0)]), readErr, readErr)
}

func reportIdentity(label string, h windows.Handle, details string) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(h, &info)
	fmt.Printf("%s handle=0x%x identity={volume:%08x file:%08x%08x} details=%s error=%T:%v\n", label, h, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, details, err, err)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
