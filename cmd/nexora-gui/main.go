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
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/nexora-dl/nexora/internal/daemon"
	"github.com/nexora-dl/nexora/internal/winshell"
	"golang.org/x/sys/windows"
)

var version = "1.5.1"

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
	procShowWindow       = user32DLL.NewProc("ShowWindow")
	procSetForegroundWin = user32DLL.NewProc("SetForegroundWindow")
	procLoadImageW       = user32DLL.NewProc("LoadImageW")
	procSendMessageW     = user32DLL.NewProc("SendMessageW")
	procMessageBoxW      = user32DLL.NewProc("MessageBoxW")
)

type windowSpec struct {
	policy    presentationPolicy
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
			policy:    interactivePopup,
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
			policy:    interactivePopup,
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
			policy:    notification,
			targetID:  id,
		}
	default:
		return windowSpec{
			width:     1280,
			height:    820,
			title:     defaultTitle,
			mutexName: dashboardMutex,
			policy:    dashboard,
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
		dataDir   string
		mode      string
		pendingID string
		jobID     string
		showVer   bool
	)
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

	// Per-window single-instance guard: let the owner apply its current presentation policy.
	if spec.mutexName != "" {
		mutexPtr, _ := windows.UTF16PtrFromString(spec.mutexName)
		hMutex, err := windows.CreateMutex(nil, false, mutexPtr)
		if err != nil {
			if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
				if hMutex != 0 {
					_ = windows.CloseHandle(hMutex)
				}
				focusWindowByPropKey(spec.mutexName)
				return 0
			}
		} else {
			defer windows.CloseHandle(hMutex)
		}
	}

	info, err := ensureDaemon(dataDir)
	if err != nil {
		if spec.policy == notification {
			return 1
		}
		showErrorBox("Unable to Start Nexora Daemon", err.Error())
		return 1
	}
	_ = os.Setenv("WEBVIEW2_DEFAULT_BACKGROUND_COLOR", "FF070B14")
	webviewData := filepath.Join(dataDir, "webview2")
	_ = os.MkdirAll(webviewData, 0o700)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	endGuard, guarded := guardInitialPaint(spec.policy)
	if !guarded && spec.policy == notification {
		// Without both hooks the WebView constructor can take keyboard focus.
		endGuard()
		return 1
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: spec.policy.interactive(),
		DataPath:  webviewData,
		WindowOptions: webview2.WindowOptions{
			Title:  spec.title,
			Width:  uint(spec.width),
			Height: uint(spec.height),
			IconId: 1,
			Center: true,
		},
	})
	endGuard()
	if w == nil {
		// Graceful fallback if Microsoft Edge WebView2 Runtime is missing.
		if spec.policy == notification {
			return 1
		}
		if err := daemon.LaunchBrowserUI(dataDir, spec.view, spec.targetID); err != nil {
			showErrorBox("Nexora WebView2 Unavailable", fmt.Sprintf("Failed to launch WebView2 or fallback browser: %v", err))
			return 1
		}
		return 0
	}
	defer w.Destroy()

	hwnd := uintptr(w.Window())
	presentation.mode = spec.policy
	installDPIHandler(hwnd)
	cloakWindow(hwnd, true)
	setWindowPropKey(hwnd, spec.mutexName)
	isPopup := spec.view != ""
	if isPopup {
		setWindowPropKey(hwnd, nexoraPopupProp)
	}
	applyDarkTheme(hwnd)
	applyWindowIcon(hwnd)
	positionAndSizeOnActiveMonitor(hwnd, spec.width, spec.height, isPopup)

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
	_ = w.Bind("nexoraCompleted", func() {
		if !isPopup {
			return
		}
		w.Dispatch(func() {
			presentation.mode = notification
			releaseTemporaryRaise(hwnd)
		})
	})
	_ = w.Bind("nexoraSetAlwaysOnTop", func(pinned bool) {
		w.Dispatch(func() {
			presentation.pinned = pinned
			presentation.temporary = false
			setAlwaysOnTop(hwnd, pinned)
		})
	})
	_ = w.Bind("nexoraMinimizeToTray", func() {
		w.Terminate()
	})
	_ = w.Bind("nexoraCloseWindow", func() {
		w.Terminate()
	})
	_ = w.Bind("nexoraPickFolder", func(initialDir string) (string, error) {
		return winshell.PickFolder(hwnd, initialDir)
	})

	var once sync.Once
	reveal := func() {
		once.Do(func() {
			w.Dispatch(func() {
				revealWindow(hwnd, presentation.mode)
			})
		})
	}
	_ = w.Bind("nexoraReady", reveal)
	u := url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", info.Port), Path: "/"}
	if spec.view != "" {
		u.RawQuery = url.Values{"view": {spec.view}, "id": {spec.targetID}}.Encode()
	}
	w.Init(fmt.Sprintf(`if (window === window.top && location.origin === %q) {
		sessionStorage.setItem("nexora_session_token", %q);
		addEventListener("DOMContentLoaded", () => requestAnimationFrame(() => requestAnimationFrame(() => window.nexoraReady())));
	}`, "http://"+u.Host, info.Token))
	timer := time.AfterFunc(5*time.Second, reveal)
	defer timer.Stop()
	w.Navigate(u.String())
	w.Run()
	return 0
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

func ensureDaemon(dataDir string) (*daemon.DaemonInfo, error) {
	if info, ok := checkDaemonHealth(dataDir); ok {
		return info, nil
	}

	selfExe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve nexora-gui executable path: %w", err)
	}
	nexoraExe := filepath.Join(filepath.Dir(selfExe), "nexora.exe")
	if _, statErr := os.Stat(nexoraExe); statErr != nil {
		return nil, fmt.Errorf("sibling binary %s not found: %w", nexoraExe, statErr)
	}

	if err := daemon.LaunchDetachedDaemon(nexoraExe, "daemon", "--data-dir="+dataDir); err != nil {
		return nil, fmt.Errorf("launch nexora daemon: %w", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := checkDaemonHealth(dataDir); ok {
			return info, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for background Nexora daemon at %s", dataDir)
}

func checkDaemonHealth(dataDir string) (*daemon.DaemonInfo, bool) {
	info, err := daemon.ReadDaemonInfo(dataDir)
	if err != nil {
		return nil, false
	}
	client := &http.Client{Timeout: 1200 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
