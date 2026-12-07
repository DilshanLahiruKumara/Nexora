//go:build !windows

package ipc

import "errors"

var errUnsupportedOS = errors.New("HKCU native messaging registry is only supported on Windows")

func defaultWriteHKCUString(_, _ string) error { return errUnsupportedOS }
func defaultReadHKCUString(_ string) (string, error) {
	return "", errUnsupportedOS
}
func defaultDeleteHKCUKey(_ string) error { return errUnsupportedOS }
