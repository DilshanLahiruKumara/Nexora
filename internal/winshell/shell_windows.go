// Package winshell provides native shell actions for the Windows desktop.
package winshell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole        = windows.NewLazySystemDLL("ole32.dll")
	shell      = windows.NewLazySystemDLL("shell32.dll")
	parseName  = shell.NewProc("SHParseDisplayName")
	selectItem = shell.NewProc("SHOpenFolderAndSelectItems")
	freeItem   = shell.NewProc("ILFree")
)

func sta(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if int32(hr) < 0 {
		return fmt.Errorf("CoInitializeEx: %#x", hr)
	}
	defer ole.NewProc("CoUninitialize").Call()
	return fn()
}

func ExistingFile(path string) (string, error) {
	if path == "" {
		return "", os.ErrInvalid
	}
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", &os.PathError{Op: "select file", Path: abs, Err: os.ErrInvalid}
	}
	return abs, nil
}

func Open(path string) error {
	abs, err := ExistingFile(path)
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return err
	}
	return sta(func() error { return windows.ShellExecute(0, nil, file, nil, nil, 1) })
}

func explorerLine(abs string) string { return "explorer.exe /select,\"" + abs + "\"" }

func ShowInFolder(path string) error {
	abs, err := ExistingFile(path)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return err
	}
	nativeErr := sta(func() error {
		var pidl uintptr
		hr, _, _ := parseName.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&pidl)), 0, 0)
		if int32(hr) < 0 || pidl == 0 {
			return fmt.Errorf("SHParseDisplayName: %#x", hr)
		}
		defer freeItem.Call(pidl)
		hr, _, _ = selectItem.Call(pidl, 0, 0, 0)
		if int32(hr) < 0 {
			return fmt.Errorf("SHOpenFolderAndSelectItems: %#x", hr)
		}
		return nil
	})
	if nativeErr == nil {
		return nil
	}
	if _, err = ExistingFile(abs); err != nil {
		return err
	}
	dir, err := windows.GetWindowsDirectory()
	if err != nil {
		return errors.Join(nativeErr, err)
	}
	cmd := exec.Command(filepath.Join(dir, "explorer.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: explorerLine(abs)}
	if err = cmd.Start(); err != nil {
		return errors.Join(nativeErr, err)
	}
	return cmd.Process.Release()
}
