//go:build windows

package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
// are closed, replacing any existing destination with write-through semantics.
func AtomicFinalize(tempPath, finalPath string) error {
	srcPtr, err := windows.UTF16PtrFromString(NormalizeLongPath(tempPath))
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(NormalizeLongPath(finalPath))
	if err != nil {
		return err
	}

	const flags = windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH
	if err := windows.MoveFileEx(srcPtr, dstPtr, flags); err != nil {
		return fmt.Errorf("MoveFileEx(%q -> %q): %w", tempPath, finalPath, err)
	}
	return nil
}
