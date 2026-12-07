package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestSemVerAndPrerelease(t *testing.T) {
	cases := []struct {
		cur  string
		cand string
		pre  bool
		want bool
	}{
		{"1.0.1", "v1.1.0", false, true},
		{"1.1.0", "v1.1.0", false, false},
		{"1.1.0", "1.0.9", false, false},
		{"1.1.0", "v1.2.0-rc.1", false, false},
		{"1.1.0", "v1.2.0-rc.1", true, true},
		{"1.2.0-rc.1", "v1.2.0", false, true},
		{"1.1.0", "v2.0.0", false, true},
	}
	for _, tc := range cases {
		got, err := IsNewerVersion(tc.cur, tc.cand, tc.pre)
		if err != nil {
			t.Fatalf("IsNewerVersion(%q, %q): %v", tc.cur, tc.cand, err)
		}
		if got != tc.want {
			t.Errorf("IsNewerVersion(%q, %q, pre=%v) = %v, want %v", tc.cur, tc.cand, tc.pre, got, tc.want)
		}
	}
}

func TestDetectInstallKind(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "nexora.exe")
	_ = os.WriteFile(exe, []byte("exe"), 0o644)

	if got := DetectInstallKind(exe); got != InstallKindPortable {
		t.Fatalf("without unins000.exe expected portable, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "unins000.exe"), []byte("unins"), 0o644)
	if got := DetectInstallKind(exe); got != InstallKindInstaller {
		t.Fatalf("with unins000.exe expected installer, got %q", got)
	}
}

func TestUpdaterCheckDownloadVerifyAndApply(t *testing.T) {
	payload := []byte("nexora-signed-inno-setup-payload-bytes-v1.2.0")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	assetName := "Nexora-Setup-v1.2.0-windows-amd64.exe"
	sumsText := fmt.Sprintf("%s  %s\n", wantHex, assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/DilshanLahiruKumara/Nexora/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:     "v1.2.0",
				HTMLURL:     srv.URL + "/releases/v1.2.0",
				Body:        "## Highlights\n- Universal 7-browser integration",
				PublishedAt: "2026-12-07T12:00:00Z",
				Assets: []githubAsset{
					{
						Name:               assetName,
						BrowserDownloadURL: srv.URL + "/download/" + assetName,
						Size:               int64(len(payload)),
					},
					{
						Name:               "SHA256SUMS.txt",
						BrowserDownloadURL: srv.URL + "/download/SHA256SUMS.txt",
						Size:               int64(len(sumsText)),
					},
				},
			})
		case "/download/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumsText))
		case "/download/" + assetName:
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	installDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(installDir, "unins000.exe"), []byte("unins"), 0o644)
	exePath := filepath.Join(installDir, "nexora.exe")
	_ = os.WriteFile(exePath, []byte("exe"), 0o644)

	updatesDir := filepath.Join(t.TempDir(), "updates")

	var paused atomic.Bool
	var shutdownCh = make(chan struct{}, 1)
	var launchedPath string
	var launchedArgs []string

	mgr := NewManager(Config{
		CurrentVersion: "1.1.0",
		APIBaseURL:     srv.URL,
		UpdatesDir:     updatesDir,
		ExePath:        exePath,
		PauseAll:       func() { paused.Store(true) },
		Shutdown: func() {
			select {
			case shutdownCh <- struct{}{}:
			default:
			}
		},
		LaunchCmd: func(p string, args []string) error {
			launchedPath = p
			launchedArgs = append([]string(nil), args...)
			return nil
		},
	})

	ctx := context.Background()
	st, err := mgr.CheckForUpdate(ctx)
	if err != nil {
		t.Fatalf("CheckForUpdate: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "1.2.0" || st.ExpectedSHA256 != wantHex {
		t.Fatalf("unexpected check status: %+v", st)
	}
	if st.InstallKind != InstallKindInstaller {
		t.Fatalf("expected installer kind, got %q", st.InstallKind)
	}

	st, err = mgr.DownloadUpdate(ctx)
	if err != nil {
		t.Fatalf("DownloadUpdate: %v", err)
	}
	if st.State != "verified" || st.VerifiedSHA256 != wantHex || st.ProgressPercent != 100 {
		t.Fatalf("unexpected download status: %+v", st)
	}

	st, err = mgr.ApplyUpdate(ctx)
	if err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	if st.State != "installing" {
		t.Fatalf("expected installing state, got %q", st.State)
	}
	if !paused.Load() {
		t.Fatalf("expected PauseAll to be called before installer launch")
	}
	if launchedPath != st.DownloadedPath {
		t.Fatalf("expected LaunchCmd path %q, got %q", st.DownloadedPath, launchedPath)
	}
	wantArgs := []string{"/SILENT", "/SP-", "/CLOSEAPPLICATIONS", "/RESTARTAPPLICATIONS", "/NORESTART"}
	if !slices.Equal(launchedArgs, wantArgs) {
		t.Fatalf("expected installer flags %v, got %v", wantArgs, launchedArgs)
	}

	select {
	case <-shutdownCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected Shutdown callback after ApplyUpdate")
	}
}

func TestUpdaterTamperedChecksumDeletesPartFileAndBlocksLaunch(t *testing.T) {
	goodPayload := []byte("authentic-release-binary")
	badPayload := []byte("tampered-release-binary!")
	goodSum := sha256.Sum256(goodPayload)
	goodHex := hex.EncodeToString(goodSum[:])

	assetName := "Nexora-Setup-v1.2.0-windows-amd64.exe"
	sumsText := fmt.Sprintf("%s  %s\n", goodHex, assetName)

	serveGood := true
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/DilshanLahiruKumara/Nexora/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v1.2.0",
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName, Size: int64(len(badPayload))},
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/download/SHA256SUMS.txt"},
				},
			})
		case "/download/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumsText))
		case "/download/" + assetName:
			if serveGood {
				_, _ = w.Write(goodPayload)
			} else {
				_, _ = w.Write(badPayload)
			}
		}
	}))
	defer srv.Close()

	installDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(installDir, "unins000.exe"), []byte("u"), 0o644)
	exePath := filepath.Join(installDir, "nexora.exe")
	updatesDir := filepath.Join(t.TempDir(), "updates")

	var launched atomic.Bool
	mgr := NewManager(Config{
		CurrentVersion: "1.1.0",
		APIBaseURL:     srv.URL,
		UpdatesDir:     updatesDir,
		ExePath:        exePath,
		LaunchCmd: func(string, []string) error {
			launched.Store(true)
			return nil
		},
	})

	// Case 1: Tampered stream during DownloadUpdate must delete .part and return ErrUpdateChecksumMismatch.
	serveGood = false
	ctx := context.Background()
	st, err := mgr.DownloadUpdate(ctx)
	if !errors.Is(err, ErrUpdateChecksumMismatch) {
		t.Fatalf("expected ErrUpdateChecksumMismatch, got %v", err)
	}
	if st.State != "error" {
		t.Fatalf("expected error state, got %q", st.State)
	}
	if _, statErr := os.Stat(filepath.Join(updatesDir, assetName+".part")); !os.IsNotExist(statErr) {
		t.Fatalf("expected tampered .part file deleted")
	}
	if _, statErr := os.Stat(filepath.Join(updatesDir, assetName)); !os.IsNotExist(statErr) {
		t.Fatalf("expected final asset absent on mismatch")
	}

	// Case 2: Valid download, then tampered on disk before ApplyUpdate -> blocked before launch.
	serveGood = true
	st, err = mgr.DownloadUpdate(ctx)
	if err != nil {
		t.Fatalf("valid DownloadUpdate failed: %v", err)
	}
	if err := os.WriteFile(st.DownloadedPath, badPayload, 0o644); err != nil {
		t.Fatalf("tamper disk file: %v", err)
	}
	_, err = mgr.ApplyUpdate(ctx)
	if !errors.Is(err, ErrUpdateChecksumMismatch) {
		t.Fatalf("expected ApplyUpdate re-verify ErrUpdateChecksumMismatch, got %v", err)
	}
	if launched.Load() {
		t.Fatalf("LaunchCmd MUST NOT be called when pre-launch SHA-256 fails")
	}
}
