package daemon

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRootFromDaemonPkg(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func TestBrandIconMultiResolutionAndPNGFrames(t *testing.T) {
	root := repoRootFromDaemonPkg(t)
	icoPath := filepath.Join(root, "assets", "nexora.ico")
	raw, err := os.ReadFile(icoPath)
	if err != nil {
		t.Fatalf("read %s: %v", icoPath, err)
	}
	if len(raw) < 6 {
		t.Fatalf("ico too small: %d bytes", len(raw))
	}

	reserved := binary.LittleEndian.Uint16(raw[0:2])
	typ := binary.LittleEndian.Uint16(raw[2:4])
	count := binary.LittleEndian.Uint16(raw[4:6])
	if reserved != 0 || typ != 1 {
		t.Fatalf("invalid ICO header: reserved=%d type=%d", reserved, typ)
	}
	if count != 6 {
		t.Fatalf("expected 6 ICO frames (16,32,48,64,128,256), got %d", count)
	}

	wantSizes := map[int]bool{16: false, 32: false, 48: false, 64: false, 128: false, 256: false}
	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

	for i := 0; i < int(count); i++ {
		entry := raw[6+i*16 : 6+(i+1)*16]
		w := int(entry[0])
		if w == 0 {
			w = 256
		}
		h := int(entry[1])
		if h == 0 {
			h = 256
		}
		if w != h {
			t.Fatalf("frame %d non-square: %dx%d", i, w, h)
		}
		if _, ok := wantSizes[w]; !ok {
			t.Fatalf("unexpected frame size %d", w)
		}
		wantSizes[w] = true

		sizeInBytes := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		if offset+sizeInBytes > len(raw) || sizeInBytes < len(pngSig) {
			t.Fatalf("frame %d (%dpx) invalid slice offset=%d len=%d total=%d", i, w, offset, sizeInBytes, len(raw))
		}
		if !bytes.Equal(raw[offset:offset+len(pngSig)], pngSig) {
			t.Fatalf("frame %d (%dpx) does not start with PNG signature", i, w)
		}
	}

	for sz, found := range wantSizes {
		if !found {
			t.Fatalf("missing required ICO resolution frame: %dx%d", sz, sz)
		}
	}
}

// Check the active object files in each executable separately. Two commands
// sharing the same resource filename is valid. Two manifests in one is not.
func TestSingleWindowsManifestPerCommand(t *testing.T) {
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = "windows", "amd64", false
	for _, name := range []string{"nexora", "nexora-gui"} {
		dir := filepath.Join(repoRootFromDaemonPkg(t), "cmd", name)
		pkg, err := ctx.ImportDir(dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, file := range pkg.SysoFiles {
			raw, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil {
				t.Fatal(err)
			}
			n := bytes.Count(raw, []byte("<assembly "))
			if n > 0 && !bytes.Contains(bytes.ToLower(raw), []byte(">permonitorv2")) {
				t.Errorf("%s: %s lacks PerMonitorV2", name, file)
			}
			count += n
		}
		if count != 1 {
			t.Errorf("%s: expected one application manifest, found %d in %v", name, count, pkg.SysoFiles)
		}
	}
}

func TestWinresManifestConfigV1(t *testing.T) {
	root := repoRootFromDaemonPkg(t)
	for _, rel := range []string{filepath.Join("winres", "winres.json"), filepath.Join("winres", "winres-gui.json")} {
		p := filepath.Join(root, rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var doc struct {
			RTManifest map[string]map[string]struct {
				ExecutionLevel string `json:"execution-level"`
				DPIAwareness   string `json:"dpi-awareness"`
				LongPathAware  bool   `json:"long-path-aware"`
			} `json:"RT_MANIFEST"`
			RTVersion map[string]map[string]struct {
				Fixed struct {
					FileVersion    string `json:"file_version"`
					ProductVersion string `json:"product_version"`
				} `json:"fixed"`
			} `json:"RT_VERSION"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		m := doc.RTManifest["#1"]["0409"]
		if !m.LongPathAware || !strings.EqualFold(m.DPIAwareness, "per monitor v2") || !strings.EqualFold(m.ExecutionLevel, "as invoker") {
			t.Fatalf("%s invalid manifest settings: %+v", rel, m)
		}
		v := doc.RTVersion["#1"]["0000"].Fixed
		if v.FileVersion == "" || v.ProductVersion == "" || (!strings.HasPrefix(v.FileVersion, "1.") || !strings.HasPrefix(v.ProductVersion, "1.")) {
			t.Fatalf("%s expected 1.x versions, got %+v", rel, v)
		}
	}
}

func TestBrowserExtensionChromeStoreCompliance(t *testing.T) {
	root := repoRootFromDaemonPkg(t)
	targets := []string{
		filepath.Join(root, "extensions", "browser", "src"),
		filepath.Join(root, "extensions", "browser", "manifests"),
		filepath.Join(root, "extensions", "browser", "package.json"),
		filepath.Join(root, "docs", "PRIVACY_POLICY.md"),
	}
	for _, target := range targets {
		err := filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(string(b)), "youtube") {
				t.Errorf("policy violation: forbidden substring in %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", target, err)
		}
	}
}
