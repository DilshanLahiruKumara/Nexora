package storage

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAtomicFinalizeCompletionTimes(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, "staged")
	dst := filepath.Join(dir, "final")
	if err := os.WriteFile(part, []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(part, old, old); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-2 * time.Second)
	if err := AtomicFinalize(part, dst); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	attrs := st.Sys().(*syscall.Win32FileAttributeData)
	for _, ft := range []syscall.Filetime{attrs.CreationTime, attrs.LastWriteTime, attrs.LastAccessTime} {
		got := time.Unix(0, ft.Nanoseconds())
		if got.Before(before) || got.After(time.Now().Add(2*time.Second)) {
			t.Fatalf("wrong completion time %v", got)
		}
	}
}
