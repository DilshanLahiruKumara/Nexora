//go:build windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// LaunchAppWindow opens url in Microsoft Edge WebView2 App Mode (`--app=`)
// when Edge is installed, falling back to the default system browser.
func LaunchAppWindow(url string) error {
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

// LaunchDetachedDaemon starts a background `nexora daemon` process and returns
// immediately without attaching console windows.
func LaunchDetachedDaemon(exePath string, args ...string) error {
	if exePath == "" {
		p, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable: %w", err)
		}
		exePath = p
	}
	cmd := exec.Command(exePath, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Stdin = nil
	return cmd.Start()
}
