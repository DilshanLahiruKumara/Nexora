//go:build !windows

package daemon

import "fmt"

var errFileActionsUnsupported = fmt.Errorf("native Windows file actions are only supported on Windows")

func OpenFileDefault(targetPath string) error {
	if _, err := validateExistingFile(targetPath); err != nil {
		return err
	}
	return errFileActionsUnsupported
}

func OpenFileWithDialog(targetPath string) error {
	if _, err := validateExistingFile(targetPath); err != nil {
		return err
	}
	return errFileActionsUnsupported
}

func OpenFileInExplorer(targetPath string) error {
	if _, err := validateExistingFile(targetPath); err != nil {
		return err
	}
	return errFileActionsUnsupported
}

func CopyFileToClipboard(targetPath string) error {
	if _, err := validateExistingFile(targetPath); err != nil {
		return err
	}
	return errFileActionsUnsupported
}
