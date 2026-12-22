package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

const payload = "cg160-open-repro-bytes\n"

type identity struct {
	volume uint32
	high   uint32
	low    uint32
}

func main() {
	if len(os.Args) == 7 && os.Args[1] == "--child" {
		want := identity{
			volume: parseID(os.Args[4]),
			high:   parseID(os.Args[5]),
			low:    parseID(os.Args[6]),
		}
		fmt.Printf("child pid=%d go=%s GODEBUG=%q denied=%s expected_identity=%+v\n", os.Getpid(), runtime.Version(), os.Getenv("GODEBUG"), os.Args[3], want)
		check(assertOpenResults(os.Args[2], want, os.Args[3] == "denied", 0))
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

	want, err := fileIdentity(path)
	check(err)
	fmt.Println("positive control before barrier:")
	check(assertOpenResults(path, want, false, 0))

	held, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	check(err)
	reportIdentity("exclusive-held", held, "requested_access=GENERIC_READ share=0 disposition=OPEN_EXISTING flags=FILE_ATTRIBUTE_NORMAL")
	fmt.Println("negative controls under same-process exclusive barrier:")
	check(assertOpenResults(path, want, true, held))
	runChild(path, "denied", want)
	verifyIdentity("exclusive-held-after-child", held, want)
	check(windows.CloseHandle(held))
	fmt.Println("barrier close returned success")

	fmt.Println("positive control after barrier release:")
	check(assertOpenResults(path, want, false, 0))
	runChild(path, "allowed", want)
}

func runChild(path, mode string, want identity) {
	cmd := exec.Command(os.Args[0], "--child", path, mode, strconv.FormatUint(uint64(want.volume), 16), strconv.FormatUint(uint64(want.high), 16), strconv.FormatUint(uint64(want.low), 16))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	check(cmd.Run())
}

func assertOpenResults(path string, want identity, denied bool, held windows.Handle) error {
	if held != 0 {
		if err := verifyIdentity("barrier-before-open-batch", held, want); err != nil {
			return err
		}
	}
	mode := "allowed"
	if denied {
		mode = "denied"
	}
	fmt.Printf("control mode=%s pid=%d path=%q\n", mode, os.Getpid(), path)

	checkGo := func(label string, open func() (*os.File, error)) error {
		f, err := open()
		if denied {
			if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				if f != nil {
					_ = f.Close()
				}
				return fmt.Errorf("%s error=%T:%v, want ERROR_SHARING_VIOLATION", label, err, err)
			}
			fmt.Printf("%s denied errno=0x%08x error=%T:%v\n", label, uint32(windows.ERROR_SHARING_VIOLATION), err, err)
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s error=%T:%v, want success", label, err, err)
		}
		return verifyRead(label, f, want)
	}
	if err := checkGo("os.Open", func() (*os.File, error) { return os.Open(path) }); err != nil {
		return err
	}
	if err := checkGo("syscall.Open(O_RDONLY|O_CLOEXEC)", func() (*os.File, error) {
		fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), path), nil
	}); err != nil {
		return err
	}

	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err := checkNative("CreateFileW(Go-equivalent args)", path, want, denied, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_EXISTING, flags); err != nil {
		return err
	}
	return checkNative("CreateFileW(previous probe args)", path, want, denied, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL)
}

func checkNative(label, path string, want identity, denied bool, access, share, disposition, flags uint32) error {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), access, share, nil, disposition, flags, 0)
	fmt.Printf("%s args={access:0x%08x share:0x%08x disposition:0x%08x flags:0x%08x} result={handle:0x%x error:%T:%v}\n", label, access, share, disposition, flags, h, err, err)
	if denied {
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			if err == nil {
				_ = windows.CloseHandle(h)
			}
			return fmt.Errorf("%s error=%T:%v, want ERROR_SHARING_VIOLATION", label, err, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s error=%T:%v, want success", label, err, err)
	}
	f := os.NewFile(uintptr(h), label)
	return verifyRead(label, f, want)
}

func verifyRead(label string, f *os.File, want identity) error {
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return fmt.Errorf("%s GetFileInformationByHandle: %w", label, err)
	}
	got := identity{volume: info.VolumeSerialNumber, high: info.FileIndexHigh, low: info.FileIndexLow}
	if got != want {
		return fmt.Errorf("%s identity=%+v, want %+v", label, got, want)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return fmt.Errorf("%s read: %w", label, err)
	}
	if !bytes.Equal(data, []byte(payload)) {
		return fmt.Errorf("%s bytes=%q, want %q", label, data, payload)
	}
	fmt.Printf("%s allowed identity=%+v bytes=%q\n", label, got, data)
	return nil
}

func fileIdentity(path string) (identity, error) {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return identity{}, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return identity{}, err
	}
	return identity{volume: info.VolumeSerialNumber, high: info.FileIndexHigh, low: info.FileIndexLow}, nil
}

func verifyIdentity(label string, h windows.Handle, want identity) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fmt.Errorf("%s handle=0x%x invalid: %w", label, h, err)
	}
	got := identity{volume: info.VolumeSerialNumber, high: info.FileIndexHigh, low: info.FileIndexLow}
	if got != want {
		return fmt.Errorf("%s identity=%+v, want %+v", label, got, want)
	}
	reportIdentity(label, h, "held")
	return nil
}

func reportIdentity(label string, h windows.Handle, details string) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(h, &info)
	fmt.Printf("%s handle=0x%x identity={volume:%08x file:%08x%08x} details=%s error=%T:%v\n", label, h, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, details, err, err)
}

func parseID(value string) uint32 {
	n, err := strconv.ParseUint(value, 16, 32)
	check(err)
	return uint32(n)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
