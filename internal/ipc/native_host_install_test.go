package ipc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInstallNativeHostAllSevenBrowsersAndPreservesOrigins(t *testing.T) {
	hostDir := filepath.Join(t.TempDir(), "native-host")
	exePath := filepath.Join(t.TempDir(), "nexora.exe")
	if err := os.WriteFile(exePath, []byte("exe"), 0o755); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}

	reg := make(map[string]string)
	writeReg := func(subkey, val string) error {
		reg[subkey] = val
		return nil
	}
	readReg := func(subkey string) (string, error) {
		v, ok := reg[subkey]
		if !ok {
			return "", fmt.Errorf("missing key %s", subkey)
		}
		return v, nil
	}
	delReg := func(subkey string) error {
		delete(reg, subkey)
		return nil
	}

	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatalf("mkdir hostDir: %v", err)
	}
	legacyWrapper := filepath.Join(hostDir, "nexora-native-host.cmd")
	if err := os.WriteFile(legacyWrapper, []byte("legacy"), 0o755); err != nil {
		t.Fatalf("write legacy wrapper: %v", err)
	}

	status, err := InstallNativeHost(InstallOptions{
		HostDir:     hostDir,
		ExePath:     exePath,
		ChromeID:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		EdgeID:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		BraveID:     "cccccccccccccccccccccccccccccccc",
		FirefoxIDs:  []string{"custom@addon.org"},
		WriteRegKey: writeReg,
		ReadRegKey:  readReg,
	})
	if err != nil {
		t.Fatalf("InstallNativeHost initial: %v", err)
	}

	if len(status.Browsers) != 7 {
		t.Fatalf("expected 7 supported browsers, got %d", len(status.Browsers))
	}
	for _, b := range status.Browsers {
		if !b.Registered || !b.ManifestExists || !b.PointsToHost {
			t.Fatalf("browser %s not cleanly registered: %+v", b.ID, b)
		}
	}
	if len(reg) != 7 {
		t.Fatalf("expected 7 HKCU keys written, got %d", len(reg))
	}

	if _, statErr := os.Stat(legacyWrapper); !os.IsNotExist(statErr) {
		t.Fatalf("expected legacy .cmd wrapper to be removed, statErr=%v", statErr)
	}
	for _, mp := range []string{status.ChromiumManifest, status.EdgeManifest, status.FirefoxManifest} {
		raw, rErr := os.ReadFile(mp)
		if rErr != nil {
			t.Fatalf("read manifest %s: %v", mp, rErr)
		}
		var doc NativeHostManifest
		if uErr := json.Unmarshal(raw, &doc); uErr != nil {
			t.Fatalf("unmarshal manifest %s: %v", mp, uErr)
		}
		if !strings.EqualFold(filepath.Clean(doc.Path), filepath.Clean(exePath)) {
			t.Fatalf("manifest %s path = %q, want direct exe %q", mp, doc.Path, exePath)
		}
	}

	// Verify --auto upgrade run preserves all prior unpacked/custom IDs.
	status2, err := InstallNativeHost(InstallOptions{
		HostDir:     hostDir,
		ExePath:     exePath,
		Auto:        true,
		WriteRegKey: writeReg,
		ReadRegKey:  readReg,
	})
	if err != nil {
		t.Fatalf("InstallNativeHost --auto: %v", err)
	}

	wantChromeA := "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"
	wantBraveC := "chrome-extension://cccccccccccccccccccccccccccccccc/"
	wantEdgeB := "chrome-extension://bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/"
	wantChromeStore := "chrome-extension://" + ChromeStoreExtensionID + "/"
	wantEdgeStore := "chrome-extension://" + EdgeStoreExtensionID + "/"

	if !slices.Contains(status2.RegisteredOrigins.ChromiumOrigins, wantChromeA) ||
		!slices.Contains(status2.RegisteredOrigins.ChromiumOrigins, wantBraveC) ||
		!slices.Contains(status2.RegisteredOrigins.ChromiumOrigins, wantChromeStore) {
		t.Fatalf("expected Chromium + Store origins preserved across --auto, got %v", status2.RegisteredOrigins.ChromiumOrigins)
	}
	if !slices.Contains(status2.RegisteredOrigins.EdgeOrigins, wantEdgeB) ||
		!slices.Contains(status2.RegisteredOrigins.EdgeOrigins, wantEdgeStore) {
		t.Fatalf("expected Edge + Store origins preserved across --auto, got %v", status2.RegisteredOrigins.EdgeOrigins)
	}
	for _, fid := range []string{FirefoxAddonID, LegacyFirefoxAddonID, "custom@addon.org"} {
		if !slices.Contains(status2.RegisteredOrigins.FirefoxIDs, fid) {
			t.Fatalf("expected Firefox ID %q preserved, got %v", fid, status2.RegisteredOrigins.FirefoxIDs)
		}
	}

	// Uninstall cleans all 7 mock HKCU keys and manifest files.
	if err := UninstallNativeHost(InstallOptions{
		HostDir:      hostDir,
		DeleteRegKey: delReg,
	}); err != nil {
		t.Fatalf("UninstallNativeHost: %v", err)
	}
	if len(reg) != 0 {
		t.Fatalf("expected 0 keys after uninstall, got %v", reg)
	}
}

func TestFirefoxManifestGeckoIDAndDataCollectionPermissions(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	ffPath := filepath.Join(root, "extensions", "browser", "manifests", "firefox.json")
	raw, err := os.ReadFile(ffPath)
	if err != nil {
		t.Fatalf("read %s: %v", ffPath, err)
	}

	var doc struct {
		Version                 string `json:"version"`
		BrowserSpecificSettings struct {
			Gecko struct {
				ID                        string `json:"id"`
				StrictMinVersion          string `json:"strict_min_version"`
				DataCollectionPermissions struct {
					Required []string `json:"required"`
				} `json:"data_collection_permissions"`
			} `json:"gecko"`
		} `json:"browser_specific_settings"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal firefox.json: %v", err)
	}
	if !strings.HasPrefix(doc.Version, "1.") {
		t.Fatalf("expected firefox manifest version 1.x, got %q", doc.Version)
	}
	if doc.BrowserSpecificSettings.Gecko.ID != FirefoxAddonID {
		t.Fatalf("expected gecko.id=%q, got %q", FirefoxAddonID, doc.BrowserSpecificSettings.Gecko.ID)
	}
	if minimum := doc.BrowserSpecificSettings.Gecko.StrictMinVersion; minimum != "140.0" {
		t.Fatalf("expected gecko.strict_min_version=140.0, got %q", minimum)
	}
	want := []string{"authenticationInfo", "browsingActivity", "websiteContent"}
	got := doc.BrowserSpecificSettings.Gecko.DataCollectionPermissions.Required
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("expected data_collection_permissions.required=%v, got %v", want, got)
	}
}
