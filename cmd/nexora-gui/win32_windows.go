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
	swShow                      = 5
	swpNoSize                   = 0x0001
	swpNoMove                   = 0x0002
	swpNoZOrder                 = 0x0004
	swpNoActivate               = 0x0010
	swpShowWindow               = 0x0040
	hwndTopMost                 = ^uintptr(0)
	hwndNoTopMost               = ^uintptr(1)
	monitorDefaultToNearest     = 0x00000002
	createNoWindow              = 0x08000000
	nexoraPopupProp             = "NexoraPopupWindow_v1"
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winPoint struct {
	X, Y int32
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
	kernel32DLL             = windows.NewLazySystemDLL("kernel32.dll")
	procGetCurrentThreadId  = kernel32DLL.NewProc("GetCurrentThreadId")
	procSetClassLongPtrW    = user32DLL.NewProc("SetClassLongPtrW")
	procInvalidateRect      = user32DLL.NewProc("InvalidateRect")
	procSetPropW            = user32DLL.NewProc("SetPropW")
	procGetPropW            = user32DLL.NewProc("GetPropW")
	procEnumWindows         = user32DLL.NewProc("EnumWindows")
	procIsWindowVisible     = user32DLL.NewProc("IsWindowVisible")
	procGetWindowRect       = user32DLL.NewProc("GetWindowRect")
	procGetClientRect       = user32DLL.NewProc("GetClientRect")
	procGetDpiForWindow     = user32DLL.NewProc("GetDpiForWindow")
	procSetWindowPos        = user32DLL.NewProc("SetWindowPos")
	procMonitorFromWindow   = user32DLL.NewProc("MonitorFromWindow")
	procMonitorFromPoint    = user32DLL.NewProc("MonitorFromPoint")
	procGetMonitorInfoW     = user32DLL.NewProc("GetMonitorInfoW")
	procGetCursorPos        = user32DLL.NewProc("GetCursorPos")
	procGetForegroundWindow = user32DLL.NewProc("GetForegroundWindow")
	procGetWinThreadProcId  = user32DLL.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput   = user32DLL.NewProc("AttachThreadInput")
	procBringWindowToTop    = user32DLL.NewProc("BringWindowToTop")
	procSetActiveWindow     = user32DLL.NewProc("SetActiveWindow")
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
		forceForegroundWindow(found, false)
		return true
	}
	return false
}

// forceForegroundWindow reliably brings a popup in front of active browser windows
// without leaving it permanently stuck on top unless keepTopMost is true.
func forceForegroundWindow(hwnd uintptr, keepTopMost bool) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(hwnd, swRestore)
	_, _, _ = procShowWindow.Call(hwnd, swShow)

	fg, _, _ := procGetForegroundWindow.Call()
	curThread, _, _ := procGetCurrentThreadId.Call()
	var fgThread uintptr
	if fg != 0 && fg != hwnd {
		fgThread, _, _ = procGetWinThreadProcId.Call(fg, 0)
	}
	attached := false
	if fgThread != 0 && fgThread != curThread {
		if ok, _, _ := procAttachThreadInput.Call(curThread, fgThread, 1); ok != 0 {
			attached = true
		}
	}
	if attached {
		defer func() { _, _, _ = procAttachThreadInput.Call(curThread, fgThread, 0) }()
	}

	_, _, _ = procSetWindowPos.Call(hwnd, hwndTopMost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	_, _, _ = procBringWindowToTop.Call(hwnd)
	_, _, _ = procSetForegroundWin.Call(hwnd)
	_, _, _ = procSetActiveWindow.Call(hwnd)

	if !keepTopMost {
		_, _, _ = procSetWindowPos.Call(hwnd, hwndNoTopMost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	}
}

func setAlwaysOnTop(hwnd uintptr, pinned bool) {
	if hwnd == 0 {
		return
	}
	z := hwndNoTopMost
	if pinned {
		z = hwndTopMost
	}
	_, _, _ = procSetWindowPos.Call(hwnd, z, 0, 0, 0, 0, swpNoSize|swpNoActivate|swpNoMove)
}

func getWindowDPI(hwnd uintptr) int {
	dpi := 96
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			dpi = int(d)
		}
	}
	return dpi
}

func calcPhysicalWindowSize(hwnd uintptr, widthDIP, heightDIP int) (int32, int32) {
	dpi := getWindowDPI(hwnd)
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
	return clientW + frameW, clientH + frameH
}

func activeMonitorWorkArea(fallbackHwnd uintptr) (winRect, bool) {
	var hMon uintptr
	var pt winPoint
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		packedPt := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
		hMon, _, _ = procMonitorFromPoint.Call(packedPt, monitorDefaultToNearest)
	}
	if hMon == 0 {
		if fg, _, _ := procGetForegroundWindow.Call(); fg != 0 {
			hMon, _, _ = procMonitorFromWindow.Call(fg, monitorDefaultToNearest)
		}
	}
	if hMon == 0 && fallbackHwnd != 0 {
		hMon, _, _ = procMonitorFromWindow.Call(fallbackHwnd, monitorDefaultToNearest)
	}
	if hMon == 0 {
		return winRect{}, false
	}
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if ok, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
		return mi.RcWork, true
	}
	return winRect{}, false
}

func countVisibleNexoraPopups(excludeHwnd uintptr) int {
	ptr, err := windows.UTF16PtrFromString(nexoraPopupProp)
	if err != nil {
		return 0
	}
	count := 0
	cb := windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		if hwnd == 0 || hwnd == excludeHwnd {
			return 1
		}
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			return 1
		}
		val, _, _ := procGetPropW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
		if val == 1 {
			count++
		}
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
	return count
}

func computeCascadedOrigin(work winRect, physW, physH int32, dpi, visiblePopups int) (int32, int32) {
	if dpi <= 0 {
		dpi = 96
	}
	workW := work.Right - work.Left
	workH := work.Bottom - work.Top
	if physW > workW {
		physW = workW
	}
	if physH > workH {
		physH = workH
	}

	x := work.Left + (workW-physW)/2
	y := work.Top + (workH-physH)/2

	if visiblePopups > 0 {
		step := int32((32*dpi + 48) / 96)
		offset := int32(visiblePopups%5) * step
		x += offset
		y += offset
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
	return x, y
}

// positionAndSizeOnActiveMonitor sizes hwnd in DPI-scaled logical CSS pixels
// and centers/cascades it cleanly on the monitor under the cursor / foreground browser.
func positionAndSizeOnActiveMonitor(hwnd uintptr, widthDIP, heightDIP int, isPopup bool) {
	if hwnd == 0 || widthDIP <= 0 || heightDIP <= 0 {
		return
	}
	physW, physH := calcPhysicalWindowSize(hwnd, widthDIP, heightDIP)

	work, ok := activeMonitorWorkArea(hwnd)
	if !ok {
		_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, uintptr(physW), uintptr(physH), swpNoMove|swpNoZOrder|swpShowWindow)
		return
	}

	workW := work.Right - work.Left
	workH := work.Bottom - work.Top
	if physW > workW {
		physW = workW
	}
	if physH > workH {
		physH = workH
	}

	visiblePopups := 0
	if isPopup {
		visiblePopups = countVisibleNexoraPopups(hwnd)
	}
	x, y := computeCascadedOrigin(work, physW, physH, getWindowDPI(hwnd), visiblePopups)

	_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(physW), uintptr(physH), swpNoZOrder|swpShowWindow)
}

func resizeWindowDIP(hwnd uintptr, widthDIP, heightDIP int) {
	if hwnd == 0 || widthDIP <= 0 || heightDIP <= 0 {
		return
	}
	physW, physH := calcPhysicalWindowSize(hwnd, widthDIP, heightDIP)

	var wr winRect
	_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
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
