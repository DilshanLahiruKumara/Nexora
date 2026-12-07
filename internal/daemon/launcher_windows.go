//go:build windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const createNoWindow = 0x08000000

// LaunchAppWindow prefers the native Win32 WebView2 desktop executable
// (`nexora-gui.exe`) located next to `nexora.exe`, falling back to Edge
// `--app=` or the default browser when absent.
func LaunchAppWindow(url string) error {
	if exe, err := os.Executable(); err == nil {
		guiExe := filepath.Join(filepath.Dir(exe), "nexora-gui.exe")
		if info, statErr := os.Stat(guiExe); statErr == nil && !info.IsDir() {
			cmd := exec.Command(guiExe, "--url", url)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
			if startErr := cmd.Start(); startErr == nil {
				return nil
			}
		}
	}
	return LaunchBrowserFallback(url)
}

// LaunchPopupWindow starts `nexora-gui.exe` in a dedicated compact mini-window
// mode (`capture`, `transfer`, or `complete`) without opening the main dashboard.
func LaunchPopupWindow(mode, targetID, targetURL string) error {
	if exe, err := os.Executable(); err == nil {
		guiExe := filepath.Join(filepath.Dir(exe), "nexora-gui.exe")
		if info, statErr := os.Stat(guiExe); statErr == nil && !info.IsDir() {
			idFlag := "--job-id"
			if mode == "capture" {
				idFlag = "--pending-id"
			}
			cmd := exec.Command(guiExe, "--mode", mode, idFlag, targetID, "--url", targetURL)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
			if startErr := cmd.Start(); startErr == nil {
				return nil
			}
		}
	}
	return LaunchBrowserFallback(targetURL)
}

// LaunchBrowserFallback opens url in Microsoft Edge App Mode (`--app=`) when
// Edge is installed, falling back to the default system browser.
func LaunchBrowserFallback(url string) error {
	for _, candidate := range edgeCandidates() {
		if _, err := os.Stat(candidate); err == nil {
			cmd := exec.Command(candidate,
				"--app="+url,
				"--window-size=1280,820",
				"--new-window",
			)
			return cmd.Start()
		}
	}
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	return cmd.Start()
}

func edgeCandidates() []string {
	var paths []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		if base := strings.TrimSpace(os.Getenv(env)); base != "" {
			paths = append(paths, filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	}
	if p, err := exec.LookPath("msedge.exe"); err == nil && p != "" {
		paths = append(paths, p)
	}
	return paths
}

// LaunchDetachedDaemon starts a background `nexora daemon` process cleanly
// without attaching or flashing a console window.
func LaunchDetachedDaemon(exePath string, args ...string) error {
	if exePath == "" {
		p, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable: %w", err)
		}
		exePath = p
	}
	cmd := exec.Command(exePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Stdin = nil
	return cmd.Start()
}
