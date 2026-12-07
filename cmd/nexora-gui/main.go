//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/nexora-dl/nexora/internal/daemon"
	"golang.org/x/sys/windows"
)

var version = "1.0.1"

const (
	windowTitle   = "Nexora — Multi-Network Download Manager"
	guiMutexName  = `Local\NexoraDesktopGUI_v1`
	wmSetIcon     = 0x0080
	iconSmall     = 0
	iconBig       = 1
	imageIcon     = 1
	lrShared      = 0x00008000
	swRestore     = 9
	mbOK          = 0x00000000
	mbIconError   = 0x00000010
)

var (
	user32DLL             = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW       = user32DLL.NewProc("FindWindowW")
	procShowWindow        = user32DLL.NewProc("ShowWindow")
	procSetForegroundWin  = user32DLL.NewProc("SetForegroundWindow")
	procLoadImageW        = user32DLL.NewProc("LoadImageW")
	procSendMessageW      = user32DLL.NewProc("SendMessageW")
	procMessageBoxW       = user32DLL.NewProc("MessageBoxW")
)

func main() {
	os.Exit(run())
}

func run() int {
	fs := flag.NewFlagSet("nexora-gui", flag.ContinueOnError)
	var (
		targetURL string
		dataDir   string
		showVer   bool
	)
	fs.StringVar(&targetURL, "url", "", "authenticated Nexora daemon UI URL")
	fs.StringVar(&dataDir, "data-dir", daemon.DefaultDataDir(), "Nexora state directory")
	fs.BoolVar(&showVer, "version", false, "print version and exit")
	_ = fs.Parse(os.Args[1:])

	if showVer {
		fmt.Println(version)
		return 0
	}

	// Single-instance guard: bring already-open Nexora GUI window to foreground.
	mutexPtr, _ := windows.UTF16PtrFromString(guiMutexName)
	hMutex, err := windows.CreateMutex(nil, false, mutexPtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if hMutex != 0 {
				_ = windows.CloseHandle(hMutex)
			}
			focusExistingWindow()
			return 0
		}
	} else {
		defer windows.CloseHandle(hMutex)
	}

	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		resolved, err := ensureDaemonURL(dataDir)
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
			Title:  windowTitle,
			Width:  1280,
			Height: 820,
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

	applyWindowIcon(uintptr(w.Window()))
	w.Navigate(targetURL)
	w.Run()
	return 0
}

func focusExistingWindow() {
	titlePtr, _ := windows.UTF16PtrFromString(windowTitle)
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	if hwnd != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
		_, _, _ = procSetForegroundWin.Call(hwnd)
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

func ensureDaemonURL(dataDir string) (string, error) {
	if info, ok := checkDaemonHealth(dataDir); ok {
		return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", info.Port, info.Token), nil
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
			return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", info.Port, info.Token), nil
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
