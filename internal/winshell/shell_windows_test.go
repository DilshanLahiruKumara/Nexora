package winshell

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestShowInFolderPathAndMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a, b & café.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	abs, err := ExistingFile(path)
	if err != nil || abs != path {
		t.Fatal(abs, err)
	}
	if explorerLine(abs) != "explorer.exe /select,\""+path+"\"" {
		t.Fatal(explorerLine(abs))
	}
	if _, err := ExistingFile(dir); !errors.Is(err, os.ErrInvalid) {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var pe *os.PathError
	if err := ShowInFolder(path); !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pe) {
		t.Fatal(err)
	}
}
