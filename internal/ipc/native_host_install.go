package ipc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// NativeHostManifest represents a browser Native Messaging host JSON manifest.
type NativeHostManifest struct {
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Path              string   `json:"path"`
	Type              string   `json:"type"`
	AllowedOrigins    []string `json:"allowed_origins,omitempty"`
	AllowedExtensions []string `json:"allowed_extensions,omitempty"`
}

// RegisteredOrigins persists extension origins/IDs across upgrades and --auto syncs.
type RegisteredOrigins struct {
	ChromiumOrigins []string `json:"chromium_origins"`
	EdgeOrigins     []string `json:"edge_origins"`
	FirefoxIDs      []string `json:"firefox_ids"`
}

// InstallOptions configures native messaging manifest generation and HKCU registration.
type InstallOptions struct {
	HostDir      string
	ExePath      string
	ChromeID     string
	EdgeID       string
	BraveID      string
	VivaldiID    string
	OperaID      string
	ExtraOrigins []string
	FirefoxIDs   []string
	Browsers     []string // optional subset of SupportedBrowsers IDs; empty = all
	Auto         bool     // preserve existing registered origins and merge store IDs

	// Registry hooks for unit testing; nil uses real HKCU registry.
	WriteRegKey  func(subkey, value string) error
	ReadRegKey   func(subkey string) (string, error)
	DeleteRegKey func(subkey string) error
}

// BrowserStatus describes the native messaging registration status for one browser.
type BrowserStatus struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	Kind           BrowserKind `json:"kind"`
	RegistryKey    string      `json:"registry_key"`
	Registered     bool        `json:"registered"`
	ManifestPath   string      `json:"manifest_path"`
	ManifestExists bool        `json:"manifest_exists"`
	PointsToHost   bool        `json:"points_to_host"`
}

// NativeHostStatus summarizes the overall native messaging host installation.
type NativeHostStatus struct {
	HostDir           string          `json:"host_dir"`
	WrapperPath       string          `json:"wrapper_path"`
	WrapperExists     bool            `json:"wrapper_exists"`
	ExePath           string          `json:"exe_path,omitempty"`
	ChromiumManifest  string          `json:"chromium_manifest"`
	EdgeManifest      string          `json:"edge_manifest"`
	FirefoxManifest   string          `json:"firefox_manifest"`
	RegisteredOrigins RegisteredOrigins `json:"registered_origins"`
	Browsers          []BrowserStatus `json:"browsers"`
}

// DefaultHostDir returns %LOCALAPPDATA%\Nexora\native-host.
func DefaultHostDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return "", fmt.Errorf("cannot locate user config dir: %w", err)
		}
		return filepath.Join(local, "Nexora", "native-host"), nil
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return filepath.Join(local, "Nexora", "native-host"), nil
	}
	return filepath.Join(base, "Nexora", "native-host"), nil
}

// NormalizeChromiumOrigin converts a bare extension ID or origin string into
// canonical Native Messaging format ("chrome-extension://<id>/").
func NormalizeChromiumOrigin(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "chrome-extension://") {
		id := strings.Trim(strings.TrimPrefix(lower, "chrome-extension://"), "/")
		if id == "" {
			return ""
		}
		return "chrome-extension://" + id + "/"
	}
	if strings.HasPrefix(lower, "extension://") {
		id := strings.Trim(strings.TrimPrefix(lower, "extension://"), "/")
		if id == "" {
			return ""
		}
		return "extension://" + id + "/"
	}
	id := strings.Trim(lower, "/")
	if id == "" {
		return ""
	}
	return "chrome-extension://" + id + "/"
}

// ManifestPaths returns the Chromium, Edge, and Firefox manifest file paths inside hostDir.
func ManifestPaths(hostDir string) (chromiumPath, edgePath, firefoxPath string) {
	return filepath.Join(hostDir, NativeHostName+".chromium.json"),
		filepath.Join(hostDir, NativeHostName+".edge.json"),
		filepath.Join(hostDir, NativeHostName+".firefox.json")
}

// InstallNativeHost writes the wrapper script, browser manifests, persisted origins,
// and HKCU registry entries for all selected browsers.
func InstallNativeHost(opts InstallOptions) (NativeHostStatus, error) {
	hostDir := strings.TrimSpace(opts.HostDir)
	if hostDir == "" {
		var err error
		hostDir, err = DefaultHostDir()
		if err != nil {
			return NativeHostStatus{}, err
		}
	}
	exePath := strings.TrimSpace(opts.ExePath)
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return NativeHostStatus{}, fmt.Errorf("resolve executable path: %w", err)
		}
	}
	absExe, err := filepath.Abs(exePath)
	if err == nil {
		exePath = absExe
	}

	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		return NativeHostStatus{}, fmt.Errorf("create host dir: %w", err)
	}

	origins := loadPersistedOrigins(hostDir)

	// Merge store IDs when compiled in.
	if o := NormalizeChromiumOrigin(ChromeStoreExtensionID); o != "" {
		origins.ChromiumOrigins = appendUnique(origins.ChromiumOrigins, o)
		origins.EdgeOrigins = appendUnique(origins.EdgeOrigins, o)
	}
	if o := NormalizeChromiumOrigin(EdgeStoreExtensionID); o != "" {
		origins.EdgeOrigins = appendUnique(origins.EdgeOrigins, o)
	}

	// Merge explicit CLI / UI IDs.
	for _, raw := range []string{opts.ChromeID, opts.BraveID, opts.VivaldiID, opts.OperaID} {
		if o := NormalizeChromiumOrigin(raw); o != "" {
			origins.ChromiumOrigins = appendUnique(origins.ChromiumOrigins, o)
		}
	}
	if o := NormalizeChromiumOrigin(opts.EdgeID); o != "" {
		origins.EdgeOrigins = appendUnique(origins.EdgeOrigins, o)
	}
	for _, raw := range opts.ExtraOrigins {
		if o := NormalizeChromiumOrigin(raw); o != "" {
			origins.ChromiumOrigins = appendUnique(origins.ChromiumOrigins, o)
			origins.EdgeOrigins = appendUnique(origins.EdgeOrigins, o)
		}
	}

	// Always include current + legacy Firefox add-on IDs.
	origins.FirefoxIDs = appendUnique(origins.FirefoxIDs, FirefoxAddonID)
	origins.FirefoxIDs = appendUnique(origins.FirefoxIDs, LegacyFirefoxAddonID)
	for _, fid := range opts.FirefoxIDs {
		if trimmed := strings.TrimSpace(fid); trimmed != "" {
			origins.FirefoxIDs = appendUnique(origins.FirefoxIDs, trimmed)
		}
	}

	origins.ChromiumOrigins = sanitizeOriginSlice(origins.ChromiumOrigins)
	origins.EdgeOrigins = sanitizeOriginSlice(origins.EdgeOrigins)
	origins.FirefoxIDs = sanitizeStringSlice(origins.FirefoxIDs)

	if err := savePersistedOrigins(hostDir, origins); err != nil {
		return NativeHostStatus{}, fmt.Errorf("save registered origins: %w", err)
	}

	// Point manifests directly to nexora.exe (eliminating .cmd / cmd.exe spawning)
	// and clean up any legacy nexora-native-host.cmd wrapper left by older installs.
	legacyWrapper := filepath.Join(hostDir, "nexora-native-host.cmd")
	_ = os.Remove(legacyWrapper)

	chromiumPath, edgePath, firefoxPath := ManifestPaths(hostDir)

	if err := writeManifestFile(chromiumPath, NativeHostManifest{
		Name:           NativeHostName,
		Description:    "Nexora Multi-NIC Download Manager Native Messaging Host",
		Path:           exePath,
		Type:           "stdio",
		AllowedOrigins: nonNilSlice(origins.ChromiumOrigins),
	}); err != nil {
		return NativeHostStatus{}, err
	}

	if err := writeManifestFile(edgePath, NativeHostManifest{
		Name:           NativeHostName,
		Description:    "Nexora Multi-NIC Download Manager Native Messaging Host",
		Path:           exePath,
		Type:           "stdio",
		AllowedOrigins: nonNilSlice(origins.EdgeOrigins),
	}); err != nil {
		return NativeHostStatus{}, err
	}

	if err := writeManifestFile(firefoxPath, NativeHostManifest{
		Name:              NativeHostName,
		Description:       "Nexora Multi-NIC Download Manager Native Messaging Host",
		Path:              exePath,
		Type:              "stdio",
		AllowedExtensions: nonNilSlice(origins.FirefoxIDs),
	}); err != nil {
		return NativeHostStatus{}, err
	}

	writeKey := opts.WriteRegKey
	if writeKey == nil {
		writeKey = defaultWriteHKCUString
	}

	targets := filterBrowsers(opts.Browsers)
	for _, b := range targets {
		manifestPath := manifestForKind(b.Kind, chromiumPath, edgePath, firefoxPath)
		if err := writeKey(b.RegistryHK, manifestPath); err != nil {
			return NativeHostStatus{}, fmt.Errorf("register HKCU for %s (%s): %w", b.ID, b.RegistryHK, err)
		}
	}

	return GetNativeHostStatus(opts)
}

// UninstallNativeHost removes HKCU NativeMessagingHosts keys and cleans hostDir manifests.
func UninstallNativeHost(opts InstallOptions) error {
	hostDir := strings.TrimSpace(opts.HostDir)
	if hostDir == "" {
		var err error
		hostDir, err = DefaultHostDir()
		if err != nil {
			return err
		}
	}

	deleteKey := opts.DeleteRegKey
	if deleteKey == nil {
		deleteKey = defaultDeleteHKCUKey
	}

	for _, b := range filterBrowsers(opts.Browsers) {
		if err := deleteKey(b.RegistryHK); err != nil {
			return fmt.Errorf("delete HKCU for %s (%s): %w", b.ID, b.RegistryHK, err)
		}
	}

	chromiumPath, edgePath, firefoxPath := ManifestPaths(hostDir)
	for _, p := range []string{
		chromiumPath,
		edgePath,
		firefoxPath,
		filepath.Join(hostDir, "nexora-native-host.cmd"),
		filepath.Join(hostDir, "registered_origins.json"),
		filepath.Join(hostDir, NativeHostName+".json"),
	} {
		_ = os.Remove(p)
	}
	return nil
}

// GetNativeHostStatus inspects all 7 supported browsers and persisted origins.
func GetNativeHostStatus(opts InstallOptions) (NativeHostStatus, error) {
	hostDir := strings.TrimSpace(opts.HostDir)
	if hostDir == "" {
		var err error
		hostDir, err = DefaultHostDir()
		if err != nil {
			return NativeHostStatus{}, err
		}
	}
	readKey := opts.ReadRegKey
	if readKey == nil {
		readKey = defaultReadHKCUString
	}

	chromiumPath, edgePath, firefoxPath := ManifestPaths(hostDir)
	manifestExe := readManifestPath(chromiumPath, edgePath, firefoxPath)
	if manifestExe == "" || strings.HasSuffix(strings.ToLower(manifestExe), ".cmd") {
		legacyWrapper := filepath.Join(hostDir, "nexora-native-host.cmd")
		if fromWrap := readExeFromWrapper(legacyWrapper); fromWrap != "" {
			manifestExe = fromWrap
		}
	}
	hostExists := fileExists(manifestExe)

	origins := loadPersistedOrigins(hostDir)
	statuses := make([]BrowserStatus, 0, len(SupportedBrowsers))
	for _, b := range SupportedBrowsers {
		expectedManifest := manifestForKind(b.Kind, chromiumPath, edgePath, firefoxPath)
		regVal, err := readKey(b.RegistryHK)
		registered := err == nil && strings.TrimSpace(regVal) != ""
		manifestExists := registered && fileExists(regVal)
		targetPath := ""
		if manifestExists {
			targetPath = readSingleManifestPath(regVal)
		}
		pointsToHost := registered &&
			strings.EqualFold(filepath.Clean(regVal), filepath.Clean(expectedManifest)) &&
			manifestExists &&
			targetPath != "" &&
			!strings.HasSuffix(strings.ToLower(targetPath), ".cmd") &&
			fileExists(targetPath)
		statuses = append(statuses, BrowserStatus{
			ID:             b.ID,
			Name:           b.Name,
			Kind:           b.Kind,
			RegistryKey:    b.RegistryHK,
			Registered:     registered,
			ManifestPath:   regVal,
			ManifestExists: manifestExists,
			PointsToHost:   pointsToHost,
		})
	}

	return NativeHostStatus{
		HostDir:           hostDir,
		WrapperPath:       manifestExe,
		WrapperExists:     hostExists,
		ExePath:           manifestExe,
		ChromiumManifest:  chromiumPath,
		EdgeManifest:      edgePath,
		FirefoxManifest:   firefoxPath,
		RegisteredOrigins: origins,
		Browsers:          statuses,
	}, nil
}

func manifestForKind(kind BrowserKind, chromiumPath, edgePath, firefoxPath string) string {
	switch kind {
	case BrowserKindEdge:
		return edgePath
	case BrowserKindFirefox:
		return firefoxPath
	default:
		return chromiumPath
	}
}

func filterBrowsers(ids []string) []BrowserTarget {
	if len(ids) == 0 {
		return SupportedBrowsers
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[strings.ToLower(strings.TrimSpace(id))] = true
	}
	var out []BrowserTarget
	for _, b := range SupportedBrowsers {
		if want[b.ID] {
			out = append(out, b)
		}
	}
	return out
}

func loadPersistedOrigins(hostDir string) RegisteredOrigins {
	var origins RegisteredOrigins
	p := filepath.Join(hostDir, "registered_origins.json")
	if data, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(data, &origins)
	}
	// Migrate from existing manifests if registered_origins.json didn't exist yet.
	chromiumPath, edgePath, firefoxPath := ManifestPaths(hostDir)
	for _, mp := range []struct {
		path string
		dst  *[]string
		ext  bool
	}{
		{chromiumPath, &origins.ChromiumOrigins, false},
		{edgePath, &origins.EdgeOrigins, false},
		{firefoxPath, &origins.FirefoxIDs, true},
	} {
		if data, err := os.ReadFile(mp.path); err == nil {
			var m NativeHostManifest
			if json.Unmarshal(data, &m) == nil {
				if mp.ext {
					for _, id := range m.AllowedExtensions {
						*mp.dst = appendUnique(*mp.dst, id)
					}
				} else {
					for _, o := range m.AllowedOrigins {
						*mp.dst = appendUnique(*mp.dst, o)
					}
				}
			}
		}
	}
	origins.ChromiumOrigins = sanitizeOriginSlice(origins.ChromiumOrigins)
	origins.EdgeOrigins = sanitizeOriginSlice(origins.EdgeOrigins)
	origins.FirefoxIDs = sanitizeStringSlice(origins.FirefoxIDs)
	return origins
}

func savePersistedOrigins(hostDir string, origins RegisteredOrigins) error {
	p := filepath.Join(hostDir, "registered_origins.json")
	data, err := json.MarshalIndent(origins, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(data, '\n'), 0o644)
}

func writeManifestFile(path string, m NativeHostManifest) error {
	// Ensure AllowedOrigins / AllowedExtensions serialize as [] instead of omitted if empty.
	type rawManifest struct {
		Name              string   `json:"name"`
		Description       string   `json:"description"`
		Path              string   `json:"path"`
		Type              string   `json:"type"`
		AllowedOrigins    []string `json:"allowed_origins,omitempty"`
		AllowedExtensions []string `json:"allowed_extensions,omitempty"`
	}
	var payload []byte
	var err error
	if m.AllowedExtensions != nil {
		payload, err = json.MarshalIndent(rawManifest{
			Name:              m.Name,
			Description:       m.Description,
			Path:              m.Path,
			Type:              m.Type,
			AllowedExtensions: m.AllowedExtensions,
		}, "", "  ")
	} else {
		// Marshal explicit allowed_origins even when empty []
		type chromiumManifest struct {
			Name           string   `json:"name"`
			Description    string   `json:"description"`
			Path           string   `json:"path"`
			Type           string   `json:"type"`
			AllowedOrigins []string `json:"allowed_origins"`
		}
		origins := m.AllowedOrigins
		if origins == nil {
			origins = []string{}
		}
		payload, err = json.MarshalIndent(chromiumManifest{
			Name:           m.Name,
			Description:    m.Description,
			Path:           m.Path,
			Type:           m.Type,
			AllowedOrigins: origins,
		}, "", "  ")
	}
	if err != nil {
		return fmt.Errorf("marshal manifest %s: %w", path, err)
	}
	return os.WriteFile(path, append(payload, '\n'), 0o644)
}

func appendUnique(slice []string, item string) []string {
	for _, existing := range slice {
		if strings.EqualFold(existing, item) {
			return slice
		}
	}
	return append(slice, item)
}

func sanitizeOriginSlice(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		norm := NormalizeChromiumOrigin(raw)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func sanitizeStringSlice(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[strings.ToLower(trimmed)] {
			continue
		}
		seen[strings.ToLower(trimmed)] = true
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func readSingleManifestPath(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var m NativeHostManifest
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	return strings.TrimSpace(m.Path)
}

func readManifestPath(paths ...string) string {
	for _, p := range paths {
		if target := readSingleManifestPath(p); target != "" {
			return target
		}
	}
	return ""
}

func readExeFromWrapper(wrapperPath string) string {
	data, err := os.ReadFile(wrapperPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, `"`) {
			if idx := strings.Index(line[1:], `"`); idx > 0 {
				return line[1 : 1+idx]
			}
		}
	}
	return ""
}
