//go:build windows

package daemon

import (
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmNull            = 0x0000
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmDestroy         = 0x0002
	wmCommand         = 0x0111
	wmAppTray         = 0x8000 + 1
	wmLButtonDbl      = 0x0203
	wmRButtonUp       = 0x0205
	wmContextMenu     = 0x007B

	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	tpmRightBtn = 0x0002
	tpmNonotify = 0x0080
	tpmReturn   = 0x0100

	cmdOpenUI       = 1001
	cmdPause        = 1002
	cmdPolite       = 1003
	cmdQuit         = 1004
	cmdCheckUpdates = 1005
)

var (
	user32DLL  = windows.NewLazySystemDLL("user32.dll")
	shell32DLL = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassExW = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32DLL.NewProc("CreateWindowExW")
	procDestroyWindow    = user32DLL.NewProc("DestroyWindow")
	procDefWindowProcW   = user32DLL.NewProc("DefWindowProcW")
	procGetMessageW      = user32DLL.NewProc("GetMessageW")
	procTranslateMessage = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW = user32DLL.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32DLL.NewProc("PostQuitMessage")
	procPostMessageW     = user32DLL.NewProc("PostMessageW")
	procLoadIconW        = user32DLL.NewProc("LoadIconW")
	procLoadImageW       = user32DLL.NewProc("LoadImageW")
	procCreatePopupMenu  = user32DLL.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32DLL.NewProc("AppendMenuW")
	procTrackPopupMenu   = user32DLL.NewProc("TrackPopupMenu")
	procDestroyMenu      = user32DLL.NewProc("DestroyMenu")
	procGetCursorPos     = user32DLL.NewProc("GetCursorPos")
	procSetForegroundWin = user32DLL.NewProc("SetForegroundWindow")
	procShellNotifyIconW = shell32DLL.NewProc("Shell_NotifyIconW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type point struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

// TrayCallbacks wires Windows tray menu selections to daemon actions.
type TrayCallbacks struct {
	OnOpenUI       func()
	OnPauseAll     func()
	OnTogglePolite func()
	OnCheckUpdates func()
	OnQuit         func()
}

var (
	trayWndProcOnce sync.Once
	trayWndProcPtr  uintptr
	trayRegistryMu  sync.Mutex
	trayRegistry    = map[uintptr]*TrayController{}
)

// TrayController manages a pure-Go Windows system tray icon on a locked OS thread.
type TrayController struct {
	cb          TrayCallbacks
	hwnd        uintptr
	doneCh      chan struct{}
	once        sync.Once
	iconMu      sync.Mutex
	nid         notifyIconDataW
	iconRemoved bool
}

// StartTray spawns the hidden Win32 window + Shell_NotifyIconW tray icon.
func StartTray(cb TrayCallbacks) *TrayController {
	tc := &TrayController{
		cb:     cb,
		doneCh: make(chan struct{}),
	}
	ready := make(chan struct{})
	go tc.run(ready)
	<-ready
	return tc
}

// RemoveIconOnly immediately deletes the tray notification icon idempotently.
func (t *TrayController) RemoveIconOnly() {
	if t == nil {
		return
	}
	t.iconMu.Lock()
	if !t.iconRemoved && t.nid.cbSize != 0 && t.nid.hWnd != 0 {
		nidCopy := t.nid
		t.iconRemoved = true
		t.iconMu.Unlock()
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nidCopy)))
		return
	}
	t.iconMu.Unlock()
}

// Close removes the tray icon and stops the Win32 message loop cleanly (bounded).
func (t *TrayController) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		t.RemoveIconOnly()
		if t.hwnd != 0 {
			_, _, _ = procPostMessageW.Call(t.hwnd, wmClose, 0, 0)
		}
		select {
		case <-t.doneCh:
		case <-time.After(1500 * time.Millisecond):
		}
	})
}

func (t *TrayController) dispatchCommand(hwnd uintptr, id int) {
	switch id {
	case cmdOpenUI:
		if t.cb.OnOpenUI != nil {
			go t.cb.OnOpenUI()
		}
	case cmdPause:
		if t.cb.OnPauseAll != nil {
			go t.cb.OnPauseAll()
		}
	case cmdPolite:
		if t.cb.OnTogglePolite != nil {
			go t.cb.OnTogglePolite()
		}
	case cmdCheckUpdates:
		if t.cb.OnCheckUpdates != nil {
			go t.cb.OnCheckUpdates()
		}
	case cmdQuit:
		t.RemoveIconOnly()
		if hwnd != 0 {
			_, _, _ = procDestroyWindow.Call(hwnd)
		}
		if t.cb.OnQuit != nil {
			go t.cb.OnQuit()
		}
	}
}

func initTrayWndProc() {
	trayWndProcOnce.Do(func() {
		name, _ := windows.UTF16PtrFromString("TaskbarCreated")
		taskbar, _, _ := user32DLL.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(name)))
		trayWndProcPtr = windows.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
			if taskbar != 0 && msg == taskbar {
				trayRegistryMu.Lock()
				tc := trayRegistry[hwnd]
				trayRegistryMu.Unlock()
				if tc != nil {
					tc.iconMu.Lock()
					if !tc.iconRemoved && tc.nid.cbSize != 0 {
						procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&tc.nid)))
					}
					tc.iconMu.Unlock()
				}
				return 0
			}
			switch msg {
			case wmAppTray:
				if lParam == wmLButtonDbl {
					trayRegistryMu.Lock()
					tc := trayRegistry[hwnd]
					trayRegistryMu.Unlock()
					if tc != nil && tc.cb.OnOpenUI != nil {
						go tc.cb.OnOpenUI()
					}
					return 0
				}
				if lParam == wmRButtonUp || lParam == wmContextMenu {
					trayRegistryMu.Lock()
					tc := trayRegistry[hwnd]
					trayRegistryMu.Unlock()
					if tc != nil {
						tc.showContextMenu(hwnd)
					}
					return 0
				}
			case wmCommand:
				id := int(wParam & 0xFFFF)
				trayRegistryMu.Lock()
				tc := trayRegistry[hwnd]
				trayRegistryMu.Unlock()
				if tc != nil {
					tc.dispatchCommand(hwnd, id)
				}
				return 0
			case wmQueryEndSession:
				return 1
			case wmEndSession:
				if wParam != 0 {
					trayRegistryMu.Lock()
					tc := trayRegistry[hwnd]
					trayRegistryMu.Unlock()
					if tc != nil {
						tc.RemoveIconOnly()
						if tc.cb.OnQuit != nil {
							go tc.cb.OnQuit()
						}
					}
				}
				return 0
			case wmClose:
				trayRegistryMu.Lock()
				tc := trayRegistry[hwnd]
				trayRegistryMu.Unlock()
				if tc != nil {
					tc.RemoveIconOnly()
				}
				_, _, _ = procDestroyWindow.Call(hwnd)
				return 0
			case wmDestroy:
				_, _, _ = procPostQuitMessage.Call(0)
				return 0
			}
			ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
			return ret
		})
	})
}

func (t *TrayController) showContextMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendMenuText(menu, cmdOpenUI, "Open Nexora")
	appendMenuText(menu, cmdPause, "Pause All Downloads")
	appendMenuText(menu, cmdPolite, "Toggle Polite Mode")
	appendMenuText(menu, cmdCheckUpdates, "Check for Updates")
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendMenuText(menu, cmdQuit, "Quit Nexora Daemon")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(hwnd)
	// TPM_RETURNCMD returns the clicked command ID directly instead of posting WM_COMMAND.
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightBtn|tpmReturn|tpmNonotify, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
	_, _, _ = procPostMessageW.Call(hwnd, wmNull, 0, 0)
	if cmd != 0 {
		t.dispatchCommand(hwnd, int(cmd))
	}
}

func appendMenuText(menu uintptr, id uintptr, label string) {
	ptr, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(ptr)))
}

func loadEmbeddedTrayIcon(mod uintptr) uintptr {
	const (
		imageIcon     = 1
		lrDefaultSize = 0x00000040
		lrShared      = 0x00008000
	)
	if mod != 0 {
		if h, _, _ := procLoadImageW.Call(mod, 1, imageIcon, 0, 0, lrDefaultSize|lrShared); h != 0 {
			return h
		}
		if h, _, _ := procLoadIconW.Call(mod, 1); h != 0 {
			return h
		}
	}
	h, _, _ := procLoadIconW.Call(0, 32512) // IDI_APPLICATION fallback
	return h
}

func (t *TrayController) run(ready chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.doneCh)

	initTrayWndProc()

	className, _ := windows.UTF16PtrFromString("NexoraTrayWindowClass")
	var mod windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &mod)
	icon := loadEmbeddedTrayIcon(uintptr(mod))

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   trayWndProcPtr,
		hInstance:     uintptr(mod),
		hIcon:         icon,
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	// Hidden top-level window (not HWND_MESSAGE) so SetForegroundWindow and
	// TrackPopupMenu external-click dismissal follow Win32 KB135788 cleanly.
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0,
		0, 0, uintptr(mod), 0,
	)
	t.hwnd = hwnd
	if hwnd == 0 {
		close(ready)
		return
	}

	trayRegistryMu.Lock()
	trayRegistry[hwnd] = t
	trayRegistryMu.Unlock()

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmAppTray,
		hIcon:            icon,
	}
	if tip, err := windows.UTF16FromString("Nexora Download Manager"); err == nil {
		copy(nid.szTip[:], tip)
	}
	t.iconMu.Lock()
	t.nid = nid
	t.iconMu.Unlock()
	// Defensively delete any leftover stale tray icon for this HWND/ID before adding.
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	close(ready)

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	t.RemoveIconOnly()
	trayRegistryMu.Lock()
	delete(trayRegistry, hwnd)
	trayRegistryMu.Unlock()
}
