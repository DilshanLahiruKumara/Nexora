//go:build windows

package updater

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func prepareUpdateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	unlock, err := lockUpdateDirectories(dir)
	if err != nil {
		return err
	}
	defer unlock()
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("updates directory is a reparse point")
	}
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)", user.User.Sid.String()))
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func createUpdateStage(dir, assetName string) (*os.File, error) {
	if err := prepareUpdateDir(dir); err != nil {
		return nil, err
	}
	unlock, err := lockUpdateDirectories(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := prepareUpdateDir(dir); err != nil {
		return nil, err
	}
	ext := filepath.Ext(assetName)
	return os.CreateTemp(dir, "nexora-update-*"+ext)
}

// openLockedUpdate denies writes and deletion until the caller closes the handle.
func lockUpdateDirectories(dir string) (func(), error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	var handles []windows.Handle
	unlock := func() {
		for _, h := range handles {
			_ = windows.CloseHandle(h)
		}
	}
	for current := dir; ; current = filepath.Dir(current) {
		p, err := windows.UTF16PtrFromString(current)
		if err != nil {
			unlock()
			return nil, err
		}
		h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			unlock()
			return nil, err
		}
		handles = append(handles, h)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			unlock()
			return nil, err
		} else if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			unlock()
			return nil, fmt.Errorf("update directory path contains a reparse point: %s", current)
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return unlock, nil
}

func openLockedUpdate(path string) (*os.File, func(), error) {
	unlock, err := lockUpdateDirectories(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		unlock()
		return nil, nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		windows.CloseHandle(h)
		unlock()
		return nil, nil, fmt.Errorf("update file is not a regular file")
	}
	return os.NewFile(uintptr(h), path), unlock, nil
}
