package media

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// A stable job-specific workspace preserves journals across retries. The
// exclusive handle is released automatically on crash, unlike a lock file.
func OpenStage(parent, key string) (string, func(bool), error) {
	digest := sha256.Sum256([]byte(key))
	dir := filepath.Join(parent, fmt.Sprintf(".nexora-media-%x", digest[:16]))
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", nil, err
	}
	created := os.Mkdir(dir, 0700)
	if err := created; err != nil && !os.IsExist(err) {
		return "", nil, err
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", nil, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return "", nil, err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", nil, fmt.Errorf("invalid media stage %q", dir)
	}
	lock, err := windows.UTF16PtrFromString(filepath.Join(dir, ".lock"))
	if err != nil {
		return "", nil, err
	}
	disposition := uint32(windows.CREATE_NEW)
	if created != nil {
		disposition = windows.OPEN_EXISTING
	}
	h, err := windows.CreateFile(lock, windows.GENERIC_WRITE, 0, nil, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", nil, err
	}
	return dir, func(done bool) {
		// Retain the lock until cleanup completes. Reject existing directories
		// without our lock file instead of adopting arbitrary user folders.
		if done {
			files, _ := os.ReadDir(dir)
			for _, file := range files {
				if file.Name() != ".lock" {
					_ = os.RemoveAll(filepath.Join(dir, file.Name()))
				}
			}
		}
		windows.CloseHandle(h)
		if done {
			_ = os.Remove(filepath.Join(dir, ".lock"))
			_ = os.Remove(dir)
		}
	}, nil
}
