//go:build windows

package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCookieDirectoryAndStaleCleanup(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	path, err := WriteNetscapeCookieFile("https://example.com/file", "session=secret")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != filepath.Join(base, "Nexora", "cookies") {
		t.Fatalf("unexpected cookie path %s", path)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	fresh, err := WriteNetscapeCookieFile("https://example.com/file", "session=fresh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(fresh), "nexora-cookies-") {
		t.Fatal(fresh)
	}
	if err := CleanupStaleCookies(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stale file remains: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh cookie removed: %v", err)
	}
}
