//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/nexora-dl/nexora/internal/daemon"
	"golang.org/x/sys/windows"
)

var version = "1.4.1"

const (
	defaultTitle   = "Nexora — Multi-Network Download Manager"
	dashboardMutex = `Local\NexoraDesktopGUI_v1`
	wmSetIcon      = 0x0080
	iconSmall      = 0
	iconBig        = 1
	imageIcon      = 1
	lrShared       = 0x00008000
	swRestore      = 9
	mbOK           = 0x00000000
	mbIconError    = 0x00000010
)

var (
	user32DLL            = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW      = user32DLL.NewProc("FindWindowW")
	procShowWindow       = user32DLL.NewProc("ShowWindow")
	procSetForegroundWin = user32DLL.NewProc("SetForegroundWindow")
	procLoadImageW       = user32DLL.NewProc("LoadImageW")
	procSendMessageW     = user32DLL.NewProc("SendMessageW")
	procMessageBoxW      = user32DLL.NewProc("MessageBoxW")
)

type windowSpec struct {
	width     int
	height    int
	title     string
	mutexName string
	view      string
	targetID  string
}

func resolveWindowSpec(mode, pendingID, jobID string) windowSpec {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "capture":
		id := strings.TrimSpace(pendingID)
		if id == "" {
			id = strings.TrimSpace(jobID)
		}
		return windowSpec{
			width:     580,
			height:    490,
			title:     "Download File Info — Nexora",
			mutexName: `Local\NexoraCapture_` + id,
			view:      "capture",
			targetID:  id,
		}
	case "transfer":
		id := strings.TrimSpace(jobID)
		return windowSpec{
			width:     580,
			height:    430,
			title:     "Downloading — Nexora",
			mutexName: `Local\NexoraTransfer_` + id,
			view:      "transfer",
			targetID:  id,
		}
	case "complete":
		id := strings.TrimSpace(jobID)
		return windowSpec{
			width:     540,
			height:    340,
			title:     "Download Complete — Nexora",
			mutexName: `Local\NexoraComplete_` + id,
			view:      "complete",
			targetID:  id,
		}
	default:
		return windowSpec{
			width:     1280,
			height:    820,
			title:     defaultTitle,
			mutexName: dashboardMutex,
			view:      "",
			targetID:  "",
		}
	}
}

func main() {
	os.Exit(run())
}

func run() int {
	fs := flag.NewFlagSet("nexora-gui", flag.ContinueOnError)
	var (
		targetURL string
		dataDir   string
		mode      string
		pendingID string
		jobID     string
		showVer   bool
	)
	fs.StringVar(&targetURL, "url", "", "authenticated Nexora daemon UI URL")
	fs.StringVar(&dataDir, "data-dir", daemon.DefaultDataDir(), "Nexora state directory")
	fs.StringVar(&mode, "mode", "dashboard", "window mode: dashboard|capture|transfer|complete")
	fs.StringVar(&pendingID, "pending-id", "", "pending confirmation ID for capture popup")
	fs.StringVar(&jobID, "job-id", "", "job ID for transfer or complete popup")
	fs.BoolVar(&showVer, "version", false, "print version and exit")
	_ = fs.Parse(os.Args[1:])

	if showVer {
		fmt.Println(version)
		return 0
	}

	spec := resolveWindowSpec(mode, pendingID, jobID)

	// Per-window single-instance guard: bring existing popup or dashboard to foreground.
	if spec.mutexName != "" {
		mutexPtr, _ := windows.UTF16PtrFromString(spec.mutexName)
		hMutex, err := windows.CreateMutex(nil, false, mutexPtr)
		if err != nil {
			if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
				if hMutex != 0 {
					_ = windows.CloseHandle(hMutex)
				}
				if !focusWindowByPropKey(spec.mutexName) {
					focusExistingWindow(spec.title)
				}
				return 0
			}
		} else {
			defer windows.CloseHandle(hMutex)
		}
	}

	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		resolved, err := ensureDaemonURL(dataDir, spec)
		if err != nil {
			showErrorBox("Unable to Start Nexora Daemon", err.Error())
			return 1
		}
		targetURL = resolved
	}

	webviewData := filepath.Join(dataDir, "webview2")
	_ = os.MkdirAll(webviewData, 0o700)

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  webviewData,
		WindowOptions: webview2.WindowOptions{
			Title:  spec.title,
			Width:  uint(spec.width),
			Height: uint(spec.height),
			IconId: 1,
			Center: true,
		},
	})
	if w == nil {
		// Graceful fallback if Microsoft Edge WebView2 Runtime is missing.
		if err := daemon.LaunchBrowserFallback(targetURL); err != nil {
			showErrorBox("Nexora WebView2 Unavailable", fmt.Sprintf("Failed to launch WebView2 or fallback browser: %v", err))
			return 1
		}
		return 0
	}
	defer w.Destroy()

	hwnd := uintptr(w.Window())
	installDPIHandler(hwnd)
	var pinnedTopMost atomic.Bool
	setWindowPropKey(hwnd, spec.mutexName)
	isPopup := spec.view != ""
	if isPopup {
		setWindowPropKey(hwnd, nexoraPopupProp)
	}
	applyDarkTheme(hwnd)
	applyWindowIcon(hwnd)
	positionAndSizeOnActiveMonitor(hwnd, spec.width, spec.height, isPopup)
	forceForegroundWindow(hwnd, false)

	_ = w.Bind("nexoraSetTitle", func(title string) {
		trimmed := strings.TrimSpace(title)
		if trimmed == "" {
			return
		}
		w.Dispatch(func() {
			w.SetTitle(trimmed)
		})
	})
	_ = w.Bind("nexoraResize", func(width, height int) {
		w.Dispatch(func() {
			resizeWindowDIP(hwnd, width, height)
		})
	})
	_ = w.Bind("nexoraSetAlwaysOnTop", func(pinned bool) {
		pinnedTopMost.Store(pinned)
		w.Dispatch(func() {
			setAlwaysOnTop(hwnd, pinned)
		})
	})
	_ = w.Bind("nexoraMinimizeToTray", func() {
		w.Terminate()
	})
	_ = w.Bind("nexoraCloseWindow", func() {
		w.Terminate()
	})
	_ = w.Bind("nexoraPickFolder", func(initialDir string) string {
		return pickFolderNative(initialDir)
	})

	w.Navigate(targetURL)
	go func() {
		time.Sleep(120 * time.Millisecond)
		w.Dispatch(func() {
			forceForegroundWindow(hwnd, pinnedTopMost.Load())
		})
	}()
	w.Run()
	return 0
}

func focusExistingWindow(title string) {
	if title == "" {
		title = defaultTitle
	}
	titlePtr, _ := windows.UTF16PtrFromString(title)
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	if hwnd != 0 {
		forceForegroundWindow(hwnd, false)
	}
}

func applyWindowIcon(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var mod windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &mod); err != nil || mod == 0 {
		return
	}
	if hBig, _, _ := procLoadImageW.Call(uintptr(mod), 1, imageIcon, 32, 32, lrShared); hBig != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hBig)
	}
	if hSmall, _, _ := procLoadImageW.Call(uintptr(mod), 1, imageIcon, 16, 16, lrShared); hSmall != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hSmall)
	}
}

func ensureDaemonURL(dataDir string, spec windowSpec) (string, error) {
	formatURL := func(info *daemon.DaemonInfo) string {
		u := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", info.Port, url.QueryEscape(info.Token))
		if spec.view != "" {
			u += fmt.Sprintf("&view=%s&id=%s", url.QueryEscape(spec.view), url.QueryEscape(spec.targetID))
		}
		return u
	}

	if info, ok := checkDaemonHealth(dataDir); ok {
		return formatURL(info), nil
	}

	selfExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve nexora-gui executable path: %w", err)
	}
	nexoraExe := filepath.Join(filepath.Dir(selfExe), "nexora.exe")
	if _, statErr := os.Stat(nexoraExe); statErr != nil {
		return "", fmt.Errorf("sibling binary %s not found: %w", nexoraExe, statErr)
	}

	if err := daemon.LaunchDetachedDaemon(nexoraExe, "daemon", "--data-dir="+dataDir); err != nil {
		return "", fmt.Errorf("launch nexora daemon: %w", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := checkDaemonHealth(dataDir); ok {
			return formatURL(info), nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "", fmt.Errorf("timed out waiting for background Nexora daemon at %s", dataDir)
}

func checkDaemonHealth(dataDir string) (*daemon.DaemonInfo, bool) {
	info, err := daemon.ReadDaemonInfo(dataDir)
	if err != nil {
		return nil, false
	}
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", info.Port), nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	return info, true
}

func showErrorBox(title, body string) {
	tPtr, _ := windows.UTF16PtrFromString(title)
	bPtr, _ := windows.UTF16PtrFromString(body)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(bPtr)), uintptr(unsafe.Pointer(tPtr)), mbOK|mbIconError)
}
