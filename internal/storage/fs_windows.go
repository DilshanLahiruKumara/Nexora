//go:build windows

package storage

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	diskSpaceSafetyMarginBytes uint64 = 16 * 1024 * 1024
	fat32MaxFileSize           int64  = 4*1024*1024*1024 - 1
)

// NormalizeLongPath converts long Windows paths (>= 240 characters) into the
// extended-length \\?\ form so file operations never hit MAX_PATH limits.
func NormalizeLongPath(p string) string {
	if p == "" {
		return p
	}
	if strings.HasPrefix(p, `\\?\`) {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if len(abs) < 240 {
		return abs
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(abs, `\\`)
	}
	return `\\?\` + abs
}

// CheckDiskSpaceAndFS verifies that dir has sufficient free space for
// expectedSize and warns/rejects FAT32 volumes for files >= 4 GiB.
func CheckDiskSpaceAndFS(dir string, expectedSize int64) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ensure output directory %q: %w", dir, err)
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}

	dirPtr, err := windows.UTF16PtrFromString(NormalizeLongPath(absDir))
	if err != nil {
		return err
	}

	var freeAvail, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(dirPtr, &freeAvail, &totalBytes, &totalFree); err != nil {
		return fmt.Errorf("GetDiskFreeSpaceEx(%q): %w", absDir, err)
	}

	if expectedSize > 0 {
		needed := uint64(expectedSize) + diskSpaceSafetyMarginBytes
		if freeAvail < needed {
			return fmt.Errorf("insufficient disk space in %q: need %d bytes, available %d bytes", absDir, needed, freeAvail)
		}
	}

	if expectedSize >= fat32MaxFileSize {
		volRoot := filepath.VolumeName(absDir)
		if volRoot != "" {
			volRoot += `\`
		} else {
			volRoot = absDir
		}
		rootPtr, err := windows.UTF16PtrFromString(volRoot)
		if err == nil {
			var fsName [64]uint16
			var maxComp, flags uint32
			if err := windows.GetVolumeInformation(rootPtr, nil, 0, nil, &maxComp, &flags, &fsName[0], uint32(len(fsName))); err == nil {
				fs := strings.ToUpper(windows.UTF16ToString(fsName[:]))
				if fs == "FAT32" || fs == "FAT" {
					return fmt.Errorf("volume %s uses %s filesystem which cannot store files >= 4 GiB (requested %d bytes)", volRoot, fs, expectedSize)
				}
			}
		}
	}

	return nil
}

// AtomicFinalize atomically moves tempPath to finalPath after all file handles
// are closed, without replacing an existing destination.
func AtomicFinalize(tempPath, finalPath string) error {
	_, err := publish(tempPath, finalPath)
	return err
}

// Pin the staged file through rename so timestamps and ownership refer to
// the file we published, even if another process subsequently replaces it.
func publish(tempPath, finalPath string) (string, error) {
	srcPtr, err := windows.UTF16PtrFromString(NormalizeLongPath(tempPath))
	if err != nil {
		return "", err
	}
	dstPtr, err := windows.UTF16PtrFromString(NormalizeLongPath(finalPath))
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(srcPtr, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	if _, err = handleIdentity(h); err != nil {
		return "", err
	}
	const flags = windows.MOVEFILE_WRITE_THROUGH
	if err := windows.MoveFileEx(srcPtr, dstPtr, flags); err != nil {
		return "", fmt.Errorf("MoveFileEx(%q -> %q): %w", tempPath, finalPath, err)
	}
	stamp := windows.NsecToFiletime(time.Now().UnixNano())
	if err := windows.SetFileTime(h, &stamp, &stamp, &stamp); err != nil {
		log.Printf("set completion times for %q: %v", finalPath, err)
	}
	// Publication is irreversible. Never retry a successful rename.
	id, err := handleIdentity(h)
	if err != nil {
		log.Printf("record identity of %q: %v", finalPath, err)
	}
	return id, nil
}

func handleIdentity(h windows.Handle) (string, error) {
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return "", err
	}
	if st.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || st.FileIndexHigh == 0 && st.FileIndexLow == 0 {
		return "", errors.New("expected a regular file with stable identity")
	}
	return fmt.Sprintf("%x:%x:%x:%x", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow, st.CreationTime.Nanoseconds()), nil
}

func FileIdentity(f *os.File) (string, error) { return handleIdentity(windows.Handle(f.Fd())) }

// RemoveOwned validates and deletes by the same handle, never by a second path lookup.
func RemoveOwned(path, id string) error {
	p, err := windows.UTF16PtrFromString(NormalizeLongPath(path))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	actual, err := handleIdentity(h)
	if err != nil {
		return err
	}
	if id == "" || actual != id {
		return fmt.Errorf("refusing to delete %q: missing or changed file identity", path)
	}
	disposition := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &disposition, 1)
}

func FinalizeUnique(tempPath, finalPath string) (string, string, error) {
	ext := filepath.Ext(finalPath)
	stem := strings.TrimSuffix(finalPath, ext)
	for n := 0; n < 10000; n++ {
		dst := finalPath
		if n > 0 {
			dst = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		id, err := publish(tempPath, dst)
		if err == nil {
			return dst, id, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", err
		}
	}
	return "", "", fmt.Errorf("too many destination collisions: %s", finalPath)
}
