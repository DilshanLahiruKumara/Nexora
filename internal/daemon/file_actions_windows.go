//go:build windows

package daemon

import (
	"fmt"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfHDROP      = 15
	gmemMoveable = 0x0002
	gmemZeroInit = 0x0040
	swShowNormal = 1
)

var (
	faShell32DLL       = windows.NewLazySystemDLL("shell32.dll")
	faProcShellExecW   = faShell32DLL.NewProc("ShellExecuteW")
	faKernel32DLL      = windows.NewLazySystemDLL("kernel32.dll")
	faProcGlobalAlloc  = faKernel32DLL.NewProc("GlobalAlloc")
	faProcGlobalLock   = faKernel32DLL.NewProc("GlobalLock")
	faProcGlobalUnlock = faKernel32DLL.NewProc("GlobalUnlock")
	faProcGlobalFree   = faKernel32DLL.NewProc("GlobalFree")
	faProcRtlMoveMem   = faKernel32DLL.NewProc("RtlMoveMemory")
	faUser32DLL        = windows.NewLazySystemDLL("user32.dll")
	faProcOpenClip     = faUser32DLL.NewProc("OpenClipboard")
	faProcCloseClip    = faUser32DLL.NewProc("CloseClipboard")
	faProcEmptyClip    = faUser32DLL.NewProc("EmptyClipboard")
	faProcSetClipData  = faUser32DLL.NewProc("SetClipboardData")
)

// OpenFileDefault opens targetPath using the default Windows shell association.
func OpenFileDefault(targetPath string) error {
	absPath, err := validateExistingFile(targetPath)
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(absPath)
	r, _, callErr := faProcShellExecW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		swShowNormal,
	)
	if r <= 32 {
		return fmt.Errorf("ShellExecuteW open failed (code=%d): %v", r, callErr)
	}
	return nil
}

// OpenFileWithDialog invokes the native Windows "Open With" application chooser.
func OpenFileWithDialog(targetPath string) error {
	absPath, err := validateExistingFile(targetPath)
	if err != nil {
		return err
	}
	cmd := exec.Command("rundll32.exe", "shell32.dll,OpenAs_RunDLL", absPath)
	return cmd.Start()
}

// OpenFileInExplorer opens Windows Explorer with targetPath highlighted.
func OpenFileInExplorer(targetPath string) error {
	absPath, err := validateExistingFile(targetPath)
	if err != nil {
		return err
	}
	cmd := exec.Command("explorer.exe", "/select,"+absPath)
	return cmd.Start()
}

// CopyFileToClipboard places targetPath onto the Windows clipboard as CF_HDROP
// so Ctrl+V works natively in Explorer, WhatsApp, Telegram, Discord, etc.
func CopyFileToClipboard(targetPath string) error {
	absPath, err := validateExistingFile(targetPath)
	if err != nil {
		return err
	}
	payload, err := BuildCFHDropPayload(absPath)
	if err != nil {
		return err
	}

	hMem, _, allocErr := faProcGlobalAlloc.Call(gmemMoveable|gmemZeroInit, uintptr(len(payload)))
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc failed: %v", allocErr)
	}
	transferred := false
	defer func() {
		if !transferred {
			_, _, _ = faProcGlobalFree.Call(hMem)
		}
	}()

	ptr, _, lockErr := faProcGlobalLock.Call(hMem)
	if ptr == 0 {
		return fmt.Errorf("GlobalLock failed: %v", lockErr)
	}
	_, _, _ = faProcRtlMoveMem.Call(ptr, uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)))
	_, _, _ = faProcGlobalUnlock.Call(hMem)

	if ok, _, openErr := faProcOpenClip.Call(0); ok == 0 {
		return fmt.Errorf("OpenClipboard failed: %v", openErr)
	}
	defer func() { _, _, _ = faProcCloseClip.Call() }()

	if ok, _, emptyErr := faProcEmptyClip.Call(); ok == 0 {
		return fmt.Errorf("EmptyClipboard failed: %v", emptyErr)
	}
	res, _, setErr := faProcSetClipData.Call(cfHDROP, hMem)
	if res == 0 {
		return fmt.Errorf("SetClipboardData(CF_HDROP) failed: %v", setErr)
	}
	transferred = true
	return nil
}
