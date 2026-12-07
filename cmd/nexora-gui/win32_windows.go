//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dwmwaUseImmersiveDarkMode   = 20
	dwmwaUseImmersiveDarkMode19 = 19
	colorRefObsidian            = 0x00160D09 // #090D16 in 0x00BBGGRR
	gclpHbrBackground           = ^uintptr(9)
	swpNoSize                   = 0x0001
	swpNoZOrder                 = 0x0004
	swpNoActivate               = 0x0010
	hwndTopMost                 = ^uintptr(0)
	hwndNoTopMost               = ^uintptr(1)
	monitorDefaultToNearest     = 0x00000002
	createNoWindow              = 0x08000000
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
}

var (
	dwmapiDLL               = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttr    = dwmapiDLL.NewProc("DwmSetWindowAttribute")
	gdi32DLL                = windows.NewLazySystemDLL("gdi32.dll")
	procCreateSolidBrush    = gdi32DLL.NewProc("CreateSolidBrush")
	procSetClassLongPtrW    = user32DLL.NewProc("SetClassLongPtrW")
	procInvalidateRect      = user32DLL.NewProc("InvalidateRect")
	procSetPropW            = user32DLL.NewProc("SetPropW")
	procGetPropW            = user32DLL.NewProc("GetPropW")
	procEnumWindows         = user32DLL.NewProc("EnumWindows")
	procGetWindowRect       = user32DLL.NewProc("GetWindowRect")
	procGetClientRect       = user32DLL.NewProc("GetClientRect")
	procGetDpiForWindow     = user32DLL.NewProc("GetDpiForWindow")
	procSetWindowPos        = user32DLL.NewProc("SetWindowPos")
	procMonitorFromWindow   = user32DLL.NewProc("MonitorFromWindow")
	procGetMonitorInfoW     = user32DLL.NewProc("GetMonitorInfoW")
)

func applyDarkTheme(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var dark uint32 = 1
	hr, _, _ := procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
	if hr != 0 {
		_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode19, uintptr(unsafe.Pointer(&dark)), 4)
	}

	if brush, _, _ := procCreateSolidBrush.Call(colorRefObsidian); brush != 0 {
		_, _, _ = procSetClassLongPtrW.Call(hwnd, gclpHbrBackground, brush)
		_, _, _ = procInvalidateRect.Call(hwnd, 0, 1)
	}
}

func setWindowPropKey(hwnd uintptr, key string) {
	if hwnd == 0 || key == "" {
		return
	}
	ptr, err := windows.UTF16PtrFromString(key)
	if err != nil {
		return
	}
	_, _, _ = procSetPropW.Call(hwnd, uintptr(unsafe.Pointer(ptr)), 1)
}

func focusWindowByPropKey(key string) bool {
	if key == "" {
		return false
	}
	ptr, err := windows.UTF16PtrFromString(key)
	if err != nil {
		return false
	}
	var found uintptr
	cb := windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		val, _, _ := procGetPropW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
		if val == 1 {
			found = hwnd
			return 0
		}
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
	if found != 0 {
		_, _, _ = procShowWindow.Call(found, swRestore)
		_, _, _ = procSetForegroundWin.Call(found)
		return true
	}
	return false
}

func setAlwaysOnTop(hwnd uintptr, pinned bool) {
	if hwnd == 0 {
		return
	}
	z := hwndNoTopMost
	if pinned {
		z = hwndTopMost
	}
	_, _, _ = procSetWindowPos.Call(hwnd, z, 0, 0, 0, 0, swpNoSize|swpNoActivate|0x0002)
}

func resizeWindowDIP(hwnd uintptr, widthDIP, heightDIP int) {
	if hwnd == 0 || widthDIP <= 0 || heightDIP <= 0 {
		return
	}
	dpi := 96
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			dpi = int(d)
		}
	}

	clientW := int32((widthDIP*dpi + 48) / 96)
	clientH := int32((heightDIP*dpi + 48) / 96)

	var wr, cr winRect
	_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))

	frameW := (wr.Right - wr.Left) - (cr.Right - cr.Left)
	frameH := (wr.Bottom - wr.Top) - (cr.Bottom - cr.Top)
	if frameW < 0 {
		frameW = 0
	}
	if frameH < 0 {
		frameH = 0
	}

	physW := clientW + frameW
	physH := clientH + frameH
	x := wr.Left
	y := wr.Top

	hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
	if hMon != 0 {
		var mi monitorInfo
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			work := mi.RcWork
			if physW > work.Right-work.Left {
				physW = work.Right - work.Left
			}
			if physH > work.Bottom-work.Top {
				physH = work.Bottom - work.Top
			}
			if x+physW > work.Right {
				x = work.Right - physW
			}
			if y+physH > work.Bottom {
				y = work.Bottom - physH
			}
			if x < work.Left {
				x = work.Left
			}
			if y < work.Top {
				y = work.Top
			}
		}
	}

	_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(physW), uintptr(physH), swpNoZOrder|swpNoActivate)
}

func pickFolderNative(initialDir string) string {
	script := `
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$owner.StartPosition = [System.Windows.Forms.FormStartPosition]::CenterScreen
$owner.ShowInTaskbar = $false
$owner.Opacity = 0
$owner.Width = 1
$owner.Height = 1
$dlg = New-Object System.Windows.Forms.FolderBrowserDialog
$dlg.Description = 'Choose download destination folder'
$dlg.UseDescriptionForTitle = $true
$dlg.ShowNewFolderButton = $true
$init = $env:NEXORA_PICK_INIT_DIR
if ($init -and (Test-Path -LiteralPath $init)) { $dlg.SelectedPath = $init }
if ($dlg.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) {
  [Console]::Out.Write($dlg.SelectedPath)
}
$owner.Dispose()
`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	cmd.Env = append(os.Environ(), "NEXORA_PICK_INIT_DIR="+strings.TrimSpace(initialDir))
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
