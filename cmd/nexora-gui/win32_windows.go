//go:build windows

package main

import (
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

type enumWindowState struct {
	key          *uint16
	exclude      uintptr
	found        uintptr
	count        int
	countVisible bool
}

var enumStates sync.Map
var enumSequence atomic.Uint64

func enumerateWindows(state *enumWindowState) {
	id := enumSequence.Add(1)
	enumStates.Store(id, state)
	defer enumStates.Delete(id)
	_, _, _ = procEnumWindows.Call(enumWindowCallback, uintptr(id))
	runtime.KeepAlive(state)
}

var enumWindowCallback = windows.NewCallback(func(hwnd, param uintptr) uintptr {
	entry, ok := enumStates.Load(uint64(param))
	if !ok {
		return 0
	}
	state := entry.(*enumWindowState)
	if state.countVisible {
		if hwnd == 0 || hwnd == state.exclude {
			return 1
		}
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
	}
	value, _, _ := procGetPropW.Call(hwnd, uintptr(unsafe.Pointer(state.key)))
	if value == 1 {
		if state.countVisible {
			state.count++
			return 1
		}
		state.found = hwnd
		return 0
	}
	return 1
})

var dpiWindows = struct {
	sync.Mutex
	old map[uintptr]uintptr
}{old: make(map[uintptr]uintptr)}
var dpiWndProc = windows.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
	dpiWindows.Lock()
	old := dpiWindows.old[hwnd]
	dpiWindows.Unlock()
	if old == 0 {
		return 0
	}
	switch msg {
	case wmReveal:
		if presentation.ready {
			revealWindow(hwnd, presentation.mode)
		}
		return 0
	case 6: // WM_ACTIVATE
		if wParam&0xffff != 0 {
			releaseTemporaryRaise(hwnd)
		}
	}
	result, _, _ := procCallWindowProcW.Call(old, hwnd, msg, wParam, lParam)
	if msg == 0x02E0 && lParam != 0 {
		var r winRect
		_, _, _ = procCopyMemory.Call(uintptr(unsafe.Pointer(&r)), lParam, unsafe.Sizeof(r))
		_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoZOrder|swpNoActivate)
	}
	if msg == 0x0082 {
		dpiWindows.Lock()
		delete(dpiWindows.old, hwnd)
		dpiWindows.Unlock()
	}
	return result
})

func installDPIHandler(hwnd uintptr) {
	old, _, _ := procSetWindowLongPtrW.Call(hwnd, ^uintptr(3), dpiWndProc) // GWLP_WNDPROC = -4
	if old != 0 {
		dpiWindows.Lock()
		dpiWindows.old[hwnd] = old
		dpiWindows.Unlock()
	}
}

const (
	dwmwaUseImmersiveDarkMode   = 20
	dwmwaUseImmersiveDarkMode19 = 19
	colorRefObsidian            = 0x00160D09 // #090D16 in 0x00BBGGRR
	gclpHbrBackground           = ^uintptr(9)
	swShowNoActivate            = 4
	swpFrameChanged             = 0x0020
	gwlExStyle                  = ^uintptr(19)
	wsExAppWindow               = 0x40000
	wsExToolWindow              = 0x80
	wsExNoActivate              = 0x08000000
	wsExTopMost                 = 8
	wmReveal                    = 0x8000 + 101
	swpNoSize                   = 0x0001
	swpNoMove                   = 0x0002
	swpNoZOrder                 = 0x0004
	swpNoActivate               = 0x0010
	swpShowWindow               = 0x0040
	hwndTopMost                 = ^uintptr(0)
	hwndNoTopMost               = ^uintptr(1)
	monitorDefaultToNearest     = 0x00000002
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
	procCopyMemory          = kernel32DLL.NewProc("RtlMoveMemory")
	procSetClassLongPtrW    = user32DLL.NewProc("SetClassLongPtrW")
	procSetWindowLongPtrW   = user32DLL.NewProc("SetWindowLongPtrW")
	procCallWindowProcW     = user32DLL.NewProc("CallWindowProcW")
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
	procIsIconic            = user32DLL.NewProc("IsIconic")
	procFlashWindowEx       = user32DLL.NewProc("FlashWindowEx")
	procPostMessage         = user32DLL.NewProc("PostMessageW")
	procGetWindowLongPtrW   = user32DLL.NewProc("GetWindowLongPtrW")
	shcoreDLL               = windows.NewLazySystemDLL("shcore.dll")
	procGetDpiForMonitor    = shcoreDLL.NewProc("GetDpiForMonitor")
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
	state := &enumWindowState{key: ptr}
	enumerateWindows(state)
	if state.found != 0 {
		// The owner knows the current view (including an in-place completion)
		// and whether the topmost bit was set by the user.
		ok, _, _ := procPostMessage.Call(state.found, wmReveal, 0, 0)
		return ok != 0
	}
	return false
}

type presentationPolicy uint32

const (
	dashboard presentationPolicy = iota
	interactivePopup
	notification
)

func (p presentationPolicy) interactive() bool { return p != notification }

// Leave a visible dashboard in its current placement, including maximized.
func (p presentationPolicy) showCommand(iconic, visible bool) uintptr {
	if !p.interactive() {
		return swShowNoActivate
	}
	if iconic {
		return swRestore
	}
	if !visible {
		return swShowNoActivate
	}
	return 0
}

func (p presentationPolicy) style(style uintptr, startup bool) uintptr {
	if p.interactive() {
		style = (style | wsExAppWindow) &^ wsExToolWindow
		if !startup {
			return style &^ wsExNoActivate
		}
	}
	return style | wsExNoActivate
}

// One WebView per GUI process. Only accessed on its locked UI thread.
type windowPresentation struct {
	mode                     presentationPolicy
	ready, pinned, temporary bool
}

var presentation windowPresentation

func (p *windowPresentation) releaseRaise() bool {
	drop := p.temporary && !p.pinned
	p.temporary = false
	return drop
}

func releaseTemporaryRaise(hwnd uintptr) {
	if presentation.releaseRaise() {
		setAlwaysOnTop(hwnd, false)
	}
}

func applyPresentationStyle(hwnd uintptr, policy presentationPolicy, startup bool) {
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	next := policy.style(style, startup)
	if style == next {
		return
	}
	if visible, _, _ := procIsWindowVisible.Call(hwnd); visible != 0 {
		cloakWindow(hwnd, true)
		procShowWindow.Call(hwnd, 0) // SW_HIDE before changing taskbar eligibility
	}
	procSetWindowLongPtrW.Call(hwnd, gwlExStyle, next)
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoActivate|swpNoSize|swpNoMove|swpNoZOrder)
}

func revealWindow(hwnd uintptr, policy presentationPolicy) {
	if hwnd == 0 {
		return
	}
	if !presentation.ready {
		applyPresentationStyle(hwnd, policy, false)
		presentation.ready = true
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	if command := policy.showCommand(iconic != 0, visible != 0); command != 0 {
		procShowWindow.Call(hwnd, command)
	}
	const show = swpNoActivate | swpShowWindow | swpNoSize | swpNoMove
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	if policy == interactivePopup {
		if style&wsExTopMost == 0 && !presentation.pinned {
			presentation.temporary = true
		}
		procSetWindowPos.Call(hwnd, hwndTopMost, 0, 0, 0, 0, show)
	} else {
		// HWND_TOP for ordinary windows. Preserve an existing user pin.
		var z uintptr
		if presentation.pinned || style&wsExTopMost != 0 {
			z = hwndTopMost
		}
		procSetWindowPos.Call(hwnd, z, 0, 0, 0, 0, show)
	}
	cloakWindow(hwnd, false)
	if !policy.interactive() {
		return
	}
	procSetForegroundWin.Call(hwnd)
	if fg, _, _ := procGetForegroundWindow.Call(); fg == hwnd {
		releaseTemporaryRaise(hwnd)
		return
	}
	// Foreground lock denied. Flash three times, without attaching input queues.
	if policy == dashboard && !presentation.pinned && style&wsExTopMost == 0 {
		setAlwaysOnTop(hwnd, true)
		setAlwaysOnTop(hwnd, false)
	}
	var flash struct {
		size                  uint32
		hwnd                  uintptr
		flags, count, timeout uint32
	}
	flash.size, flash.hwnd, flash.flags, flash.count = uint32(unsafe.Sizeof(flash)), hwnd, 3, 3
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&flash)))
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

func calcPhysicalWindowSizeForDPI(hwnd uintptr, widthDIP, heightDIP, dpi int) (int32, int32) {
	if dpi <= 0 {
		dpi = 96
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
	currentDPI := getWindowDPI(hwnd)
	return clientW + int32((int(frameW)*dpi+currentDPI/2)/currentDPI), clientH + int32((int(frameH)*dpi+currentDPI/2)/currentDPI)
}

func calcPhysicalWindowSize(hwnd uintptr, widthDIP, heightDIP int) (int32, int32) {
	return calcPhysicalWindowSizeForDPI(hwnd, widthDIP, heightDIP, getWindowDPI(hwnd))
}

func activeMonitorWorkArea(fallbackHwnd uintptr) (winRect, uintptr, bool) {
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
		return winRect{}, 0, false
	}
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if ok, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
		return mi.RcWork, hMon, true
	}
	return winRect{}, 0, false
}

func monitorDPI(hMon, hwnd uintptr) int {
	var x, y uint32
	if hMon != 0 && procGetDpiForMonitor.Find() == nil {
		if hr, _, _ := procGetDpiForMonitor.Call(hMon, 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y))); hr == 0 && x > 0 {
			return int(x)
		}
	}
	return getWindowDPI(hwnd)
}

func countVisibleNexoraPopups(excludeHwnd uintptr) int {
	ptr, err := windows.UTF16PtrFromString(nexoraPopupProp)
	if err != nil {
		return 0
	}
	state := &enumWindowState{key: ptr, exclude: excludeHwnd, countVisible: true}
	enumerateWindows(state)
	return state.count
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
	work, mon, ok := activeMonitorWorkArea(hwnd)
	dpi := monitorDPI(mon, hwnd)
	physW, physH := calcPhysicalWindowSizeForDPI(hwnd, widthDIP, heightDIP, dpi)
	if !ok {
		_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, uintptr(physW), uintptr(physH), swpNoMove|swpNoZOrder|swpShowWindow|swpNoActivate)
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
	x, y := computeCascadedOrigin(work, physW, physH, dpi, visiblePopups)

	_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(physW), uintptr(physH), swpNoZOrder|swpShowWindow|swpNoActivate)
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

func cloakWindow(hwnd uintptr, cloak bool) {
	var value int32
	if cloak {
		value = 1
	}
	procDwmSetWindowAttr.Call(hwnd, 13, uintptr(unsafe.Pointer(&value)), 4) // DWMWA_CLOAK
}

// go-webview2 shows its HWND before NewWithOptions returns. Observe only
// this UI thread during construction so the first paint is cloaked too.
var startupPolicy atomic.Uint32

// The underlying WebView calls SW_SHOW and SetFocus itself. Veto those
// activation requests during construction, even before the HWND is returned.
var startupFocusGuard = windows.NewCallback(func(code, wParam, lParam uintptr) uintptr {
	if code == 5 || code == 9 { // HCBT_ACTIVATE, HCBT_SETFOCUS
		return 1
	}
	next, _, _ := user32DLL.NewProc("CallNextHookEx").Call(0, code, wParam, lParam)
	return next
})
var startupCallback = windows.NewCallback(func(code, wParam, lParam uintptr) uintptr {
	if int32(code) >= 0 && lParam != 0 {
		var message struct {
			lParam, wParam uintptr
			msg            uint32
			hwnd           uintptr
		}
		procCopyMemory.Call(uintptr(unsafe.Pointer(&message)), lParam, unsafe.Sizeof(message))
		const wmCreate = 1
		const wmShowWindow = 0x18
		if message.msg == wmCreate || (message.msg == wmShowWindow && message.wParam != 0) {
			var class [32]uint16
			user32DLL.NewProc("GetClassNameW").Call(message.hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
			if windows.UTF16ToString(class[:]) == "webview" {
				cloakWindow(message.hwnd, true)
				if message.msg == wmCreate {
					applyPresentationStyle(message.hwnd, presentationPolicy(startupPolicy.Load()), true)
				}
			}
		}
	}
	result, _, _ := user32DLL.NewProc("CallNextHookEx").Call(0, code, wParam, lParam)
	return result
})

func guardInitialPaint(policy presentationPolicy) (func(), bool) {
	startupPolicy.Store(uint32(policy))
	thread, _, _ := procGetCurrentThreadId.Call()
	const whCallWndProc = 4
	const whCBT = 5
	focusHook, _, _ := user32DLL.NewProc("SetWindowsHookExW").Call(whCBT, startupFocusGuard, 0, thread)
	hook, _, _ := user32DLL.NewProc("SetWindowsHookExW").Call(whCallWndProc, startupCallback, 0, thread)
	return func() {
		if focusHook != 0 {
			user32DLL.NewProc("UnhookWindowsHookEx").Call(focusHook)
		}
		if hook != 0 {
			user32DLL.NewProc("UnhookWindowsHookEx").Call(hook)
		}
	}, focusHook != 0 && hook != 0
}
