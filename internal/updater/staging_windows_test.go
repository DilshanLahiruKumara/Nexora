//go:build windows

package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateStageLockedAgainstReplacement(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updates")
	f, err := createUpdateStage(dir, "setup.exe")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	if _, err := f.WriteString("verified"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	locked, unlock, err := openLockedUpdate(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tampered"), 0600); err == nil {
		t.Error("write succeeded while installer was locked")
	}
	if err := os.Remove(path); err == nil {
		t.Error("delete succeeded while installer was locked")
	}
	locked.Close()
	unlock()
}

func TestUpdateStageRejectsReparseFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.exe")
	if err := os.WriteFile(target, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.exe")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	f, unlock, err := openLockedUpdate(link)
	if err == nil {
		f.Close()
		unlock()
		t.Fatal("reparse file accepted")
	}
}
