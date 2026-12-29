package torrent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteOnlyTorrentOwnedFiles(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.claimPart("id", dir, "folder/file"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "folder", "file")
	if err := os.Rename(path+".part", path); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(dir, "folder", "user")
	if err := os.WriteFile(sibling, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.claimPart("id", dir, "folder/user"); err != nil {
		t.Fatal(err)
	}
	m := Manager{store: s, entries: map[string]*managedEntry{"id": {rec: Record{ID: "id", Name: "folder", SaveDir: dir}}}}
	if err := m.Delete("id", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("owned file still present")
	}
	if data, _ := os.ReadFile(sibling); string(data) != "keep" {
		t.Fatal("sibling removed")
	}
}
