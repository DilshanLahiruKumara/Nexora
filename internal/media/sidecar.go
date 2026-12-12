// Package media implements Nexora's extractor-only yt-dlp bridge, native
// multi-interface HLS/DASH segment engine, AES-128 segment decryption, and
// real-time FFmpeg remux/conversion pipeline.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ErrToolNotFound indicates a required external media sidecar (yt-dlp or ffmpeg)
// is not installed in %LOCALAPPDATA%\Nexora\bin or PATH.
var ErrToolNotFound = errors.New("required media tool not found")

const (
	WingetInstallHint = "winget install yt-dlp.yt-dlp Gyan.FFmpeg"
	ytDlpReleaseURL   = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe"
	ytDlpSumsURL      = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/SHA2-256SUMS"
)

// ToolStatus describes availability, resolved path, and version of one sidecar binary.
type ToolStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Source    string `json:"source,omitempty"` // "local_bin", "path", or "missing"
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ToolsStatusReport summarizes readiness of external media sidecars.
type ToolsStatusReport struct {
	LocalBinDir string       `json:"local_bin_dir"`
	WingetHint  string       `json:"winget_hint"`
	Tools       []ToolStatus `json:"tools"`
	Ready       bool         `json:"ready"` // true when yt-dlp and ffmpeg are both available
}

// LocalBinDir returns Nexora's user-scoped sidecar directory (%LOCALAPPDATA%\Nexora\bin).
func LocalBinDir() string {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
			base = cfg
		}
	}
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "Nexora", "bin")
}

// ResolveTool searches %LOCALAPPDATA%\Nexora\bin first and then PATH for name.
func ResolveTool(name string) (path string, source string, ok bool) {
	exeName := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(exeName), ".exe") {
		exeName += ".exe"
	}

	localPath := filepath.Join(LocalBinDir(), exeName)
	if st, err := os.Stat(localPath); err == nil && !st.IsDir() {
		return localPath, "local_bin", true
	}

	if found, err := exec.LookPath(exeName); err == nil && found != "" {
		return found, "path", true
	}
	return "", "missing", false
}

// CheckToolsStatus probes yt-dlp, ffmpeg, and ffprobe availability and versions.
func CheckToolsStatus(ctx context.Context) ToolsStatusReport {
	names := []struct {
		name string
		flag string
	}{
		{name: "yt-dlp", flag: "--version"},
		{name: "ffmpeg", flag: "-version"},
		{name: "ffprobe", flag: "-version"},
	}

	type probeResult struct {
		version string
		err     error
	}

	statuses := make([]ToolStatus, len(names))
	var wg sync.WaitGroup

	for i, item := range names {
		i, item := i, item
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, src, ok := ResolveTool(item.name)
			ts := ToolStatus{
				Name:      item.name,
				Available: ok,
				Path:      p,
				Source:    src,
			}
			if ok {
				tCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				ch := make(chan probeResult, 1)
				go func() {
					defer cancel()
					cmd := exec.CommandContext(tCtx, p, item.flag)
					cmd.WaitDelay = 500 * time.Millisecond
					out, err := cmd.Output()
					if err != nil {
						ch <- probeResult{err: err}
						return
					}
					line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
					ch <- probeResult{version: line}
				}()
				select {
				case res := <-ch:
					if res.err != nil {
						ts.Error = res.err.Error()
					} else {
						ts.Version = res.version
					}
				case <-tCtx.Done():
					ts.Error = "version check timed out"
				}
			}
			statuses[i] = ts
		}()
	}
	wg.Wait()

	hasYtDlp := len(statuses) > 0 && statuses[0].Available
	hasFFmpeg := len(statuses) > 1 && statuses[1].Available

	return ToolsStatusReport{
		LocalBinDir: LocalBinDir(),
		WingetHint:  WingetInstallHint,
		Tools:       statuses,
		Ready:       hasYtDlp && hasFFmpeg,
	}
}

// InstallTools downloads the official yt-dlp.exe release binary with SHA-256
// verification into targetDir (defaulting to LocalBinDir()) and checks whether
// ffmpeg/ffprobe need installation via winget.
func InstallTools(ctx context.Context, client *http.Client, targetDir string, logFn func(string)) error {
	if targetDir == "" {
		targetDir = LocalBinDir()
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	if logFn == nil {
		logFn = func(string) {}
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create sidecar dir %s: %w", targetDir, err)
	}

	// Install yt-dlp.exe only if not already resolvable.
	if _, _, ok := ResolveTool("yt-dlp"); !ok {
		logFn("Fetching official yt-dlp SHA2-256SUMS...")
		sumsBody, err := httpGetLimited(ctx, client, ytDlpSumsURL, 256*1024)
		if err != nil {
			return fmt.Errorf("download yt-dlp checksums: %w", err)
		}
		wantSHA, err := parseSHA256Sums(sumsBody, "yt-dlp.exe")
		if err != nil {
			return err
		}

		logFn("Downloading official yt-dlp.exe from GitHub Releases...")
		tmpPath := filepath.Join(targetDir, "yt-dlp.exe.tmp")
		gotSHA, err := downloadAndHashFile(ctx, client, ytDlpReleaseURL, tmpPath)
		if err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("download yt-dlp.exe: %w", err)
		}
		if !strings.EqualFold(gotSHA, wantSHA) {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("yt-dlp.exe SHA-256 mismatch: got %s want %s", gotSHA, wantSHA)
		}
		destPath := filepath.Join(targetDir, "yt-dlp.exe")
		if err := os.Rename(tmpPath, destPath); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("install yt-dlp.exe: %w", err)
		}
		logFn("Installed yt-dlp.exe (SHA-256 verified) -> " + destPath)
	} else {
		logFn("yt-dlp is already installed.")
	}

	if _, _, ok := ResolveTool("ffmpeg"); !ok {
		logFn("FFmpeg not found automatically. Run `" + WingetInstallHint + "` to install FFmpeg/ffprobe, or place ffmpeg.exe and ffprobe.exe in " + targetDir)
	} else {
		logFn("ffmpeg is already installed.")
	}
	return nil
}

func httpGetLimited(ctx context.Context, client *http.Client, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Nexora/0.6")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func parseSHA256Sums(body []byte, filename string) (string, error) {
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && strings.EqualFold(filepath.Base(fields[1]), filename) {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("SHA-256 entry for %q not found in checksums manifest", filename)
}

func downloadAndHashFile(ctx context.Context, client *http.Client, rawURL, destPath string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Nexora/0.6")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, rawURL)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	mw := io.MultiWriter(f, h)
	_, copyErr := io.Copy(mw, resp.Body)
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if syncErr != nil {
		return "", syncErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
