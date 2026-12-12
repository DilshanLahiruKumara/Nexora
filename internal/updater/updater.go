package updater

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultRepoOwner = "DilshanLahiruKumara"
	DefaultRepoName  = "Nexora"
	DefaultAPIBase   = "https://api.github.com"

	InstallKindInstaller = "installer"
	InstallKindPortable  = "portable"
)

var (
	// ErrUpdateChecksumMismatch indicates that the downloaded update asset did not match SHA256SUMS.txt.
	ErrUpdateChecksumMismatch = errors.New("update asset SHA-256 checksum mismatch")
	// ErrUpdateChecksumMissing indicates that SHA256SUMS.txt did not contain a digest for the target asset.
	ErrUpdateChecksumMissing = errors.New("update asset SHA-256 digest missing from SHA256SUMS.txt")
	// ErrNoUpdateAvailable indicates no newer release is ready for download/install.
	ErrNoUpdateAvailable = errors.New("no newer update is available")
)

// Config configures the Nexora auto-updater manager.
type Config struct {
	CurrentVersion string
	RepoOwner      string
	RepoName       string
	APIBaseURL     string
	UpdatesDir     string
	ExePath        string
	InstallKind    string // optional override ("installer" | "portable"); empty auto-detects unins000.exe
	ClientFactory  func(timeout time.Duration) (*http.Client, error)
	PauseAll       func()
	Shutdown       func()
	LaunchCmd      func(exePath string, args []string) error
}

// Status captures the live state of update discovery, verification, and installation.
type Status struct {
	CurrentVersion  string  `json:"current_version"`
	LatestVersion   string  `json:"latest_version,omitempty"`
	UpdateAvailable bool    `json:"update_available"`
	State           string  `json:"state"`        // idle, checking, available, up_to_date, downloading, verified, installing, error
	InstallKind     string  `json:"install_kind"` // installer | portable
	AssetName       string  `json:"asset_name,omitempty"`
	AssetURL        string  `json:"asset_url,omitempty"`
	AssetSize       int64   `json:"asset_size,omitempty"`
	ChecksumURL     string  `json:"checksum_url,omitempty"`
	ExpectedSHA256  string  `json:"expected_sha256,omitempty"`
	VerifiedSHA256  string  `json:"verified_sha256,omitempty"`
	DownloadedPath  string  `json:"downloaded_path,omitempty"`
	DownloadedBytes int64   `json:"downloaded_bytes"`
	TotalBytes      int64   `json:"total_bytes"`
	ProgressPercent float64 `json:"progress_percent"`
	ReleaseNotes    string  `json:"release_notes,omitempty"`
	ReleaseURL      string  `json:"release_url,omitempty"`
	PublishedAt     string  `json:"published_at,omitempty"`
	LastCheckedAt   string  `json:"last_checked_at,omitempty"`
	Error           string  `json:"error,omitempty"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	HTMLURL     string        `json:"html_url"`
	Body        string        `json:"body"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Manager handles GitHub Release checks, routed SHA-256 downloads, and silent Inno Setup upgrades.
type Manager struct {
	cfg Config

	mu     sync.RWMutex
	status Status
	opMu   sync.Mutex // serializes check/download/install operations
}

// DetectInstallKind returns "installer" when unins000.exe exists next to exePath, else "portable".
func DetectInstallKind(exePath string) string {
	dir := filepath.Dir(strings.TrimSpace(exePath))
	if dir == "" || dir == "." {
		return InstallKindPortable
	}
	unins := filepath.Join(dir, "unins000.exe")
	if info, err := os.Stat(unins); err == nil && !info.IsDir() {
		return InstallKindInstaller
	}
	return InstallKindPortable
}

// DefaultUpdatesDir returns %LOCALAPPDATA%\Nexora\updates.
func DefaultUpdatesDir() string {
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return filepath.Join(local, "Nexora", "updates")
	}
	if cfg, err := os.UserConfigDir(); err == nil {
		return filepath.Join(cfg, "Nexora", "updates")
	}
	return filepath.Join(os.TempDir(), "Nexora", "updates")
}

// NewManager creates an updater Manager with sensible defaults.
func NewManager(cfg Config) *Manager {
	if strings.TrimSpace(cfg.RepoOwner) == "" {
		cfg.RepoOwner = DefaultRepoOwner
	}
	if strings.TrimSpace(cfg.RepoName) == "" {
		cfg.RepoName = DefaultRepoName
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = DefaultAPIBase
	} else {
		cfg.APIBaseURL = strings.TrimRight(cfg.APIBaseURL, "/")
	}
	if strings.TrimSpace(cfg.UpdatesDir) == "" {
		cfg.UpdatesDir = DefaultUpdatesDir()
	}
	if strings.TrimSpace(cfg.ExePath) == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.ExePath = exe
		}
	}
	if strings.TrimSpace(cfg.InstallKind) == "" {
		cfg.InstallKind = DetectInstallKind(cfg.ExePath)
	}
	if cfg.ClientFactory == nil {
		cfg.ClientFactory = func(timeout time.Duration) (*http.Client, error) {
			return &http.Client{Timeout: timeout}, nil
		}
	}
	if cfg.LaunchCmd == nil {
		cfg.LaunchCmd = func(exePath string, args []string) error {
			cmd := exec.Command(exePath, args...)
			return cmd.Start()
		}
	}

	return &Manager{
		cfg: cfg,
		status: Status{
			CurrentVersion: strings.TrimPrefix(strings.TrimSpace(cfg.CurrentVersion), "v"),
			State:          "idle",
			InstallKind:    cfg.InstallKind,
		},
	}
}

// Status returns a snapshot of the current update state.
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *Manager) setStatus(fn func(*Status)) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(&m.status)
	return m.status
}

// StartAutoCheckLoop checks shortly after startup and periodically thereafter when shouldCheck() is true.
func (m *Manager) StartAutoCheckLoop(ctx context.Context, shouldCheck func() bool, initialDelay, interval time.Duration) {
	if initialDelay <= 0 {
		initialDelay = 15 * time.Second
	}
	if interval <= 0 {
		interval = 12 * time.Hour
	}
	go func() {
		timer := time.NewTimer(initialDelay)
		defer timer.Stop()

		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if shouldCheck == nil || shouldCheck() {
				_, _ = m.CheckForUpdate(ctx)
			}
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if shouldCheck == nil || shouldCheck() {
					_, _ = m.CheckForUpdate(ctx)
				}
			}
		}
	}()
}

// CheckForUpdate queries the GitHub latest release API using Nexora's active routing client.
func (m *Manager) CheckForUpdate(ctx context.Context) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.setStatus(func(s *Status) {
		s.State = "checking"
		s.Error = ""
	})

	client, err := m.cfg.ClientFactory(25 * time.Second)
	if err != nil {
		return m.failStatus(fmt.Errorf("create routed HTTP client: %w", err))
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/latest", m.cfg.APIBaseURL, m.cfg.RepoOwner, m.cfg.RepoName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return m.failStatus(fmt.Errorf("build release request: %w", err))
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Nexora-Updater/"+m.status.CurrentVersion)

	resp, err := client.Do(req)
	if err != nil {
		return m.failStatus(fmt.Errorf("query GitHub releases: %w", err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return m.failStatus(fmt.Errorf("GitHub releases API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return m.failStatus(fmt.Errorf("decode GitHub release JSON: %w", err))
	}

	latestVer := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	newer := false
	if !rel.Draft && latestVer != "" {
		isNewer, err := IsNewerVersion(m.status.CurrentVersion, latestVer, false)
		if err != nil {
			return m.failStatus(fmt.Errorf("compare versions (%q vs %q): %w", m.status.CurrentVersion, latestVer, err))
		}
		newer = isNewer
	}

	targetAsset, checksumAsset := selectReleaseAssets(rel.Assets, m.cfg.InstallKind)
	var expectedSHA string
	if newer && checksumAsset.BrowserDownloadURL != "" && targetAsset.Name != "" {
		if sums, err := m.fetchChecksums(ctx, client, checksumAsset.BrowserDownloadURL); err == nil {
			if digest, ok := lookupChecksum(sums, targetAsset.Name); ok {
				expectedSHA = digest
			}
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	st := m.setStatus(func(s *Status) {
		s.LatestVersion = latestVer
		s.UpdateAvailable = newer
		s.ReleaseNotes = rel.Body
		s.ReleaseURL = rel.HTMLURL
		s.PublishedAt = rel.PublishedAt
		s.LastCheckedAt = now
		s.Error = ""
		if newer {
			s.State = "available"
			s.AssetName = targetAsset.Name
			s.AssetURL = targetAsset.BrowserDownloadURL
			s.AssetSize = targetAsset.Size
			s.TotalBytes = targetAsset.Size
			s.ChecksumURL = checksumAsset.BrowserDownloadURL
			s.ExpectedSHA256 = expectedSHA
			// Preserve already-verified file if checking the same version again.
			if s.VerifiedSHA256 != "" && s.VerifiedSHA256 == expectedSHA && fileExists(s.DownloadedPath) {
				s.State = "verified"
				s.ProgressPercent = 100
			} else {
				s.DownloadedBytes = 0
				s.ProgressPercent = 0
				s.VerifiedSHA256 = ""
				s.DownloadedPath = ""
			}
		} else {
			s.State = "up_to_date"
			s.AssetName = ""
			s.AssetURL = ""
			s.AssetSize = 0
			s.ChecksumURL = ""
			s.ExpectedSHA256 = ""
			s.VerifiedSHA256 = ""
			s.DownloadedPath = ""
			s.DownloadedBytes = 0
			s.TotalBytes = 0
			s.ProgressPercent = 0
		}
	})
	return st, nil
}

// DownloadUpdate downloads SHA256SUMS.txt and the release asset, enforcing constant-time SHA-256 verification.
func (m *Manager) DownloadUpdate(ctx context.Context) (Status, error) {
	if !m.Status().UpdateAvailable {
		if _, err := m.CheckForUpdate(ctx); err != nil {
			return m.Status(), err
		}
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	cur := m.Status()
	if !cur.UpdateAvailable {
		return cur, ErrNoUpdateAvailable
	}
	if cur.AssetURL == "" || cur.AssetName == "" {
		return m.failStatus(fmt.Errorf("no matching Windows %s asset in latest release", cur.InstallKind))
	}
	if cur.ChecksumURL == "" {
		return m.failStatus(fmt.Errorf("SHA256SUMS.txt asset missing from latest release; refusing unverified update"))
	}

	// If already downloaded and verified cleanly on disk, verify again and return.
	if cur.DownloadedPath != "" && cur.VerifiedSHA256 != "" && fileExists(cur.DownloadedPath) {
		if actual, err := hashFileSHA256(cur.DownloadedPath); err == nil && constantTimeHexEqual(actual, cur.VerifiedSHA256) {
			return m.setStatus(func(s *Status) {
				s.State = "verified"
				s.ProgressPercent = 100
				s.Error = ""
			}), nil
		}
	}

	client, err := m.cfg.ClientFactory(30 * time.Minute)
	if err != nil {
		return m.failStatus(fmt.Errorf("create routed download client: %w", err))
	}

	sums, err := m.fetchChecksums(ctx, client, cur.ChecksumURL)
	if err != nil {
		return m.failStatus(fmt.Errorf("fetch SHA256SUMS.txt: %w", err))
	}
	expectedHex, ok := lookupChecksum(sums, cur.AssetName)
	if !ok {
		return m.failStatus(fmt.Errorf("%w: %s", ErrUpdateChecksumMissing, cur.AssetName))
	}

	if err := prepareUpdateDir(m.cfg.UpdatesDir); err != nil {
		return m.failStatus(fmt.Errorf("create updates dir: %w", err))
	}

	m.setStatus(func(s *Status) {
		s.State = "downloading"
		s.ExpectedSHA256 = expectedHex
		s.DownloadedBytes = 0
		s.TotalBytes = cur.AssetSize
		s.ProgressPercent = 0
		s.Error = ""
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur.AssetURL, nil)
	if err != nil {
		return m.failStatus(fmt.Errorf("build asset request: %w", err))
	}
	req.Header.Set("User-Agent", "Nexora-Updater/"+cur.CurrentVersion)

	resp, err := client.Do(req)
	if err != nil {
		return m.failStatus(fmt.Errorf("download update asset: %w", err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return m.failStatus(fmt.Errorf("asset download returned HTTP %d", resp.StatusCode))
	}

	total := resp.ContentLength
	if total <= 0 {
		total = cur.AssetSize
	}

	f, err := createUpdateStage(m.cfg.UpdatesDir, cur.AssetName)
	if err != nil {
		return m.failStatus(fmt.Errorf("open temp update file: %w", err))
	}
	partPath := f.Name()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var written int64
	var writeErr error
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				writeErr = err
				break
			}
			_, _ = hasher.Write(buf[:n])
			written += int64(n)
			m.setStatus(func(s *Status) {
				s.DownloadedBytes = written
				s.TotalBytes = total
				if total > 0 {
					pct := (float64(written) / float64(total)) * 100
					if pct > 100 {
						pct = 100
					}
					s.ProgressPercent = pct
				}
			})
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			writeErr = readErr
			break
		}
	}
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if writeErr == nil {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			writeErr = err
		} else {
			diskHash := sha256.New()
			if _, err := io.Copy(diskHash, f); err != nil {
				writeErr = err
			} else if !constantTimeHexEqual(hex.EncodeToString(diskHash.Sum(nil)), expectedHex) {
				writeErr = ErrUpdateChecksumMismatch
			}
		}
	}
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(partPath)
		return m.failStatus(fmt.Errorf("stream update asset: %w", writeErr))
	}
	if closeErr != nil {
		_ = os.Remove(partPath)
		return m.failStatus(fmt.Errorf("close temp update file: %w", closeErr))
	}

	actualHex := hex.EncodeToString(hasher.Sum(nil))
	if !constantTimeHexEqual(actualHex, expectedHex) {
		_ = os.Remove(partPath)
		return m.failStatus(fmt.Errorf("%w: got %s, expected %s", ErrUpdateChecksumMismatch, actualHex, expectedHex))
	}

	st := m.setStatus(func(s *Status) {
		s.State = "verified"
		s.VerifiedSHA256 = actualHex
		s.DownloadedPath = partPath
		s.DownloadedBytes = written
		if total > 0 {
			s.TotalBytes = total
		} else {
			s.TotalBytes = written
		}
		s.ProgressPercent = 100
		s.Error = ""
	})
	return st, nil
}

// ApplyUpdate re-verifies the downloaded installer's SHA-256, pauses active downloads,
// launches the silent Inno Setup installer, and triggers clean daemon shutdown.
func (m *Manager) ApplyUpdate(_ context.Context) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	cur := m.Status()
	if cur.DownloadedPath == "" || !fileExists(cur.DownloadedPath) {
		return m.failStatus(fmt.Errorf("verified update asset not found on disk"))
	}
	expected := cur.VerifiedSHA256
	if cur.ExpectedSHA256 != "" {
		expected = cur.ExpectedSHA256
	}
	if expected == "" {
		return m.failStatus(ErrUpdateChecksumMissing)
	}

	lockedFile, unlockDirs, err := openLockedUpdate(cur.DownloadedPath)
	if err != nil {
		return m.failStatus(fmt.Errorf("re-verify update checksum: %w", err))
	}
	defer unlockDirs()
	defer lockedFile.Close()
	h := sha256.New()
	if _, err := io.Copy(h, lockedFile); err != nil {
		return m.failStatus(fmt.Errorf("re-verify update checksum: %w", err))
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !constantTimeHexEqual(actual, expected) {
		_ = lockedFile.Close()
		_ = os.Remove(cur.DownloadedPath)
		m.setStatus(func(s *Status) {
			s.DownloadedPath = ""
			s.VerifiedSHA256 = ""
		})
		return m.failStatus(fmt.Errorf("%w: file modified before launch (got %s, expected %s)", ErrUpdateChecksumMismatch, actual, expected))
	}

	if cur.InstallKind != InstallKindInstaller || !strings.HasSuffix(strings.ToLower(cur.DownloadedPath), ".exe") {
		return m.failStatus(fmt.Errorf("portable install cannot run silent installer; verified archive is ready at %s", cur.DownloadedPath))
	}

	if m.cfg.PauseAll != nil {
		m.cfg.PauseAll()
	}

	args := []string{
		"/SILENT",
		"/SP-",
		"/CLOSEAPPLICATIONS",
		"/RESTARTAPPLICATIONS",
		"/NORESTART",
	}
	if err := m.cfg.LaunchCmd(cur.DownloadedPath, args); err != nil {
		return m.failStatus(fmt.Errorf("launch silent installer: %w", err))
	}

	st := m.setStatus(func(s *Status) {
		s.State = "installing"
		s.Error = ""
	})

	if m.cfg.Shutdown != nil {
		go func() {
			time.Sleep(250 * time.Millisecond)
			m.cfg.Shutdown()
		}()
	}

	return st, nil
}

func (m *Manager) failStatus(err error) (Status, error) {
	st := m.setStatus(func(s *Status) {
		s.State = "error"
		s.Error = err.Error()
	})
	return st, err
}

func (m *Manager) fetchChecksums(ctx context.Context, client *http.Client, url string) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Nexora-Updater/"+m.status.CurrentVersion)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d fetching SHA256SUMS.txt", resp.StatusCode)
	}
	return ParseSHA256Sums(io.LimitReader(resp.Body, 256*1024))
}

// ParseSHA256Sums parses GNU coreutils / GitHub Release style SHA256SUMS.txt files.
func ParseSHA256Sums(r io.Reader) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = filepath.Base(strings.TrimSpace(name))
		if name != "" {
			out[strings.ToLower(name)] = digest
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no valid SHA-256 entries found in checksums file")
	}
	return out, nil
}

func lookupChecksum(sums map[string]string, assetName string) (string, bool) {
	digest, ok := sums[strings.ToLower(filepath.Base(strings.TrimSpace(assetName)))]
	return digest, ok
}

func selectReleaseAssets(assets []githubAsset, installKind string) (target githubAsset, checksum githubAsset) {
	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		if lower == "sha256sums.txt" {
			checksum = a
			continue
		}
		if installKind == InstallKindPortable {
			if strings.Contains(lower, "windows-amd64") && strings.HasSuffix(lower, ".zip") && target.Name == "" {
				target = a
			}
		} else {
			if strings.HasPrefix(lower, "nexora-setup-") && strings.Contains(lower, "windows-amd64") && strings.HasSuffix(lower, ".exe") {
				target = a
			}
		}
	}
	// If portable zip wasn't published, fall back to installer exe so user can still inspect/download.
	if target.Name == "" {
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.HasPrefix(lower, "nexora-setup-") && strings.HasSuffix(lower, ".exe") {
				target = a
				break
			}
		}
	}
	return target, checksum
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func constantTimeHexEqual(aHex, bHex string) bool {
	aBytes, errA := hex.DecodeString(strings.ToLower(strings.TrimSpace(aHex)))
	bBytes, errB := hex.DecodeString(strings.ToLower(strings.TrimSpace(bHex)))
	if errA != nil || errB != nil || len(aBytes) != sha256.Size || len(bBytes) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(aBytes, bBytes) == 1
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
