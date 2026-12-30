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

// protectedDirs lists folders Nexora must never re-stamp. A variable so tests
// can substitute temporary directories.
var protectedDirs = func() ([]string, error) {
	var out []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Downloads, windows.FOLDERID_Profile} {
		dir, err := windows.KnownFolderPath(id, 0)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(dir) {
			return nil, errors.New("invalid known folder")
		}
		out = append(out, filepath.Clean(dir))
	}
	return out, nil
}

// pathWithin reports whether path is dir itself or lies underneath it.
func pathWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, `..\`)
}

type dirID struct {
	vol, high, low uint32
}

func lookupDirID(path string) (dirID, bool) {
	p, err := windows.UTF16PtrFromString(NormalizeLongPath(path))
	if err != nil {
		return dirID{}, false
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return dirID{}, false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return dirID{}, false
	}
	return dirID{vol: info.VolumeSerialNumber, high: info.FileIndexHigh, low: info.FileIndexLow}, true
}

func longPath(p string) (string, error) {
	src, err := windows.UTF16PtrFromString(NormalizeLongPath(p))
	if err != nil {
		return "", err
	}
	size := max(260, len(p)+16)
	for i := 0; i < 4; i++ {
		buf := make([]uint16, size)
		n, err := windows.GetLongPathName(src, &buf[0], uint32(len(buf)))
		if err != nil {
			return "", err
		}
		if int(n) >= len(buf) {
			size = int(n) + 1
			continue
		}
		out := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
		return filepath.Clean(out), nil
	}
	return "", fmt.Errorf("GetLongPathName(%q): path kept growing", p)
}

func finalPathByHandle(h windows.Handle) (string, error) {
	size := 260
	for i := 0; i < 4; i++ {
		buf := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(n) >= len(buf) {
			size = int(n) + 1
			continue
		}
		return windows.UTF16ToString(buf[:n]), nil
	}
	return "", errors.New("GetFinalPathNameByHandle: path kept growing")
}

// TouchDirChain sets LastWriteTime to now on the folders from finalPath's parent
// up to and including baseDir. NTFS only updates the immediate parent, which
// leaves the download root looking stale in Explorer. It does nothing when
// finalPath is outside baseDir, or when baseDir is a volume root or contains
// Downloads or the user profile.
func TouchDirChain(finalPath, baseDir string) error {
	if !filepath.IsAbs(finalPath) || !filepath.IsAbs(baseDir) {
		return nil
	}
	base := filepath.Clean(baseDir)
	dir := filepath.Dir(filepath.Clean(finalPath))
	volume := filepath.VolumeName(base)
	// Only local drive paths. Reject device namespaces, UNC and drive roots.
	// Defer pathWithin until after longPath so mixed 8.3 short/long inputs match.
	if len(volume) != 2 || base == volume+"\\" {
		return nil
	}
	var err error
	base, err = longPath(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	dir, err = longPath(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	volume = filepath.VolumeName(base)
	if len(volume) != 2 || base == volume+"\\" || !pathWithin(dir, base) {
		return nil
	}
	protected, err := protectedDirs()
	if err != nil {
		return err
	}
	protectedIDs := make(map[dirID]struct{}, len(protected))
	for _, p := range protected {
		lp, lErr := longPath(p)
		if lErr != nil {
			if !errors.Is(lErr, os.ErrNotExist) {
				return lErr
			}
			lp = filepath.Clean(p)
		}
		if pathWithin(lp, base) {
			return nil
		}
		if id, ok := lookupDirID(lp); ok {
			protectedIDs[id] = struct{}{}
		}
	}

	// Pin ancestors too. OPEN_REPARSE_POINT only protects the last component
	// of each CreateFile call. Never modify anything until all checks pass.
	var managed []windows.Handle
	current := volume + "\\"
	for _, part := range strings.Split(dir[len(current):], "\\") {
		if part == "" || strings.TrimRight(part, " .") != part || !filepath.IsLocal(part) {
			return nil
		}
		current = filepath.Join(current, part)
		access := uint32(windows.FILE_READ_ATTRIBUTES)
		touch := pathWithin(current, base)
		if touch {
			access |= windows.FILE_WRITE_ATTRIBUTES
		}
		p, err := windows.UTF16PtrFromString(NormalizeLongPath(current))
		if err != nil {
			return err
		}
		h, err := windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			return err
		}
		if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
			return nil
		}
		if touch {
			if _, blocked := protectedIDs[dirID{vol: info.VolumeSerialNumber, high: info.FileIndexHigh, low: info.FileIndexLow}]; blocked {
				return nil
			}
			final, err := finalPathByHandle(h)
			if err != nil {
				return err
			}
			if !strings.EqualFold(final, `\\?\`+current) {
				return nil
			}
			managed = append(managed, h)
		}
	}
	stamp := windows.NsecToFiletime(time.Now().UnixNano())
	var errs []error
	for _, h := range managed {
		if err := windows.SetFileTime(h, nil, nil, &stamp); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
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
