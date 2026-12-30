//go:build windows

package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const createNoWindow = 0x08000000

// LaunchAppWindow prefers the native Win32 WebView2 desktop executable
// (`nexora-gui.exe`) located next to `nexora.exe`, falling back to Edge
// `--app=` or the default browser when absent.
func LaunchAppWindow(dataDir string) error {
	if exe, err := os.Executable(); err == nil {
		guiExe := filepath.Join(filepath.Dir(exe), "nexora-gui.exe")
		if info, statErr := os.Stat(guiExe); statErr == nil && !info.IsDir() {
			cmd := exec.Command(guiExe, "--data-dir", dataDir)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
			if startErr := cmd.Start(); startErr == nil {
				return nil
			}
		}
	}
	return LaunchBrowserUI(dataDir, "", "")
}

// LaunchPopupWindow starts `nexora-gui.exe` in a dedicated compact mini-window
// mode (`capture`, `transfer`, or `complete`) without opening the main dashboard.
func LaunchPopupWindow(mode, targetID, dataDir string) error {
	if exe, err := os.Executable(); err == nil {
		guiExe := filepath.Join(filepath.Dir(exe), "nexora-gui.exe")
		if info, statErr := os.Stat(guiExe); statErr == nil && !info.IsDir() {
			idFlag := "--job-id"
			if mode == "capture" {
				idFlag = "--pending-id"
			}
			cmd := exec.Command(guiExe, "--mode", mode, idFlag, targetID, "--data-dir", dataDir)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
			if startErr := cmd.Start(); startErr == nil {
				return nil
			}
		}
	}
	if mode == "complete" {
		// A browser fallback would activate a tab while the user is typing.
		return fmt.Errorf("native completion popup unavailable")
	}
	return LaunchBrowserUI(dataDir, mode, targetID)
}

func LaunchBrowserUI(dataDir, mode, id string) error {
	info, err := ReadDaemonInfo(dataDir)
	if err != nil {
		return err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", info.Port)
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/browser-ticket", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var ticket string
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&ticket) != nil || ticket == "" {
		return fmt.Errorf("browser launch authorization failed: %s", resp.Status)
	}
	q := url.Values{"ticket": {ticket}}
	if mode != "" {
		q.Set("view", mode)
		q.Set("id", id)
	}
	return launchBrowserFallback(base + "/browser-launch?" + q.Encode())
}

// launchBrowserFallback opens url in Microsoft Edge App Mode (`--app=`) when
// Edge is installed, falling back to the default system browser.
func launchBrowserFallback(url string) error {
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
