//go:build windows

package storage

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

var testOld = time.Now().Add(-48 * time.Hour).Truncate(time.Second)

func ageDirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.Chtimes(d, testOld, testOld); err != nil {
			t.Fatal(err)
		}
	}
}

func dirTimes(t *testing.T, dir string) (created, written time.Time) {
	t.Helper()
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := st.Sys().(*syscall.Win32FileAttributeData)
	return time.Unix(0, a.CreationTime.Nanoseconds()), time.Unix(0, a.LastWriteTime.Nanoseconds())
}

func stale(t *testing.T, dir string) bool {
	t.Helper()
	_, written := dirTimes(t, dir)
	return written.Before(time.Now().Add(-24 * time.Hour))
}

func withProtected(t *testing.T, dirs ...string) {
	t.Helper()
	prev := protectedDirs
	protectedDirs = func() ([]string, error) { return dirs, nil }
	t.Cleanup(func() { protectedDirs = prev })
}

func TestTouchDirChain(t *testing.T) {
	downloads := filepath.Join(t.TempDir(), "Downloads")
	base := filepath.Join(downloads, "Nexora")
	leaf := filepath.Join(base, "Archives", "Deep")
	outside := filepath.Join(downloads, "Other")
	for _, d := range []string{leaf, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	all := []string{leaf, filepath.Dir(leaf), base, downloads, outside}
	withProtected(t, downloads)

	ageDirs(t, all...)
	createdBefore, _ := dirTimes(t, base)
	if err := TouchDirChain(filepath.Join(leaf, "f.zip"), base); err != nil {
		t.Fatal(err)
	}
	for _, d := range all[:3] {
		if stale(t, d) {
			t.Fatalf("%s not refreshed", d)
		}
	}
	if createdAfter, _ := dirTimes(t, base); !createdAfter.Equal(createdBefore) {
		t.Fatal("creation time changed")
	}
	if !stale(t, downloads) || !stale(t, outside) {
		t.Fatal("touched a folder above or beside the base")
	}

	// A file outside the base, and a base that is Downloads or above it, are no-ops.
	for _, c := range []struct{ final, base string }{
		{filepath.Join(outside, "f.zip"), base},
		{filepath.Join(leaf, "f.zip"), downloads},
		{filepath.Join(leaf, "f.zip"), filepath.Dir(downloads)},
		{filepath.Join(leaf, "f.zip"), ""},
	} {
		ageDirs(t, all...)
		if err := TouchDirChain(c.final, c.base); err != nil {
			t.Fatal(err)
		}
		for _, d := range all {
			if !stale(t, d) {
				t.Fatalf("base %q touched %s", c.base, d)
			}
		}
	}
}

func TestTouchDirChainSkipsJunction(t *testing.T) {
	withProtected(t)
	base := t.TempDir()
	target := t.TempDir()
	link := filepath.Join(base, "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v %s", err, out)
	}
	ageDirs(t, target)
	if err := TouchDirChain(filepath.Join(link, "f.zip"), base); err != nil {
		t.Fatal(err)
	}
	if !stale(t, target) {
		t.Fatal("followed a junction")
	}
}

func TestTouchDirChainRejectsNestedJunction(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "Nexora")
	target := filepath.Join(root, "Outside")
	deep := filepath.Join(target, "Deep")
	for _, d := range []string{base, deep} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "Archives")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
	withProtected(t, root)
	ageDirs(t, base, target, deep)
	for _, dir := range []string{base, link, filepath.Join(link, "Deep")} {
		if err := TouchDirChain(filepath.Join(link, "Deep", "file.zip"), dir); err != nil {
			t.Fatal(err)
		}
		if !stale(t, deep) || !stale(t, target) || !stale(t, base) {
			t.Fatal("partially touched a rejected chain")
		}
	}
}

func TestTouchDirChainRequiresKnownFolders(t *testing.T) {
	base := t.TempDir()
	withProtected(t)
	protectedDirs = func() ([]string, error) { return nil, os.ErrPermission }
	ageDirs(t, base)
	if TouchDirChain(filepath.Join(base, "file.zip"), base) == nil || !stale(t, base) {
		t.Fatal("failed open")
	}
}

func shortPath(t *testing.T, p string) string {
	t.Helper()
	src, err := windows.UTF16PtrFromString(NormalizeLongPath(p))
	if err != nil {
		t.Fatal(err)
	}
	size := max(260, len(p)+16)
	for i := 0; i < 4; i++ {
		buf := make([]uint16, size)
		n, err := windows.GetShortPathName(src, &buf[0], uint32(len(buf)))
		if err != nil {
			t.Fatal(err)
		}
		if int(n) >= len(buf) {
			size = int(n) + 1
			continue
		}
		return windows.UTF16ToString(buf[:n])
	}
	t.Fatalf("GetShortPathName(%q): path kept growing", p)
	return ""
}

func TestTouchDirChainShortPath(t *testing.T) {
	downloads := filepath.Join(t.TempDir(), "LongRunnerAdminDir", "Downloads")
	base := filepath.Join(downloads, "Nexora")
	leaf := filepath.Join(base, "Archives", "Deep")
	if err := os.MkdirAll(leaf, 0o755); err != nil {
		t.Fatal(err)
	}
	all := []string{leaf, filepath.Dir(leaf), base, downloads}
	withProtected(t, downloads)

	shortLeaf := shortPath(t, leaf)
	shortBase := shortPath(t, base)
	shortDownloads := shortPath(t, downloads)
	if shortLeaf == leaf {
		t.Logf("note: volume did not generate an 8.3 short name for %q", leaf)
	}

	// 1. Both finalPath and baseDir given as 8.3 short paths.
	ageDirs(t, all...)
	if err := TouchDirChain(filepath.Join(shortLeaf, "f.zip"), shortBase); err != nil {
		t.Fatal(err)
	}
	for _, d := range all[:3] {
		if stale(t, d) {
			t.Fatalf("short/short: %s not refreshed (leaf=%q base=%q)", d, shortLeaf, shortBase)
		}
	}
	if !stale(t, downloads) {
		t.Fatal("short/short: touched protected downloads dir")
	}

	// 2. Mixed long/short combinations.
	for _, c := range []struct {
		name, final, base string
	}{
		{"long/short", filepath.Join(leaf, "f.zip"), shortBase},
		{"short/long", filepath.Join(shortLeaf, "f.zip"), base},
	} {
		ageDirs(t, all...)
		if err := TouchDirChain(c.final, c.base); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, d := range all[:3] {
			if stale(t, d) {
				t.Fatalf("%s: %s not refreshed", c.name, d)
			}
		}
		if !stale(t, downloads) {
			t.Fatalf("%s: touched protected downloads dir", c.name)
		}
	}

	// 3. Protected folder passed via its 8.3 short path must still be rejected.
	ageDirs(t, all...)
	if err := TouchDirChain(filepath.Join(shortLeaf, "f.zip"), shortDownloads); err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		if !stale(t, d) {
			t.Fatalf("short protected base touched %s", d)
		}
	}
}
