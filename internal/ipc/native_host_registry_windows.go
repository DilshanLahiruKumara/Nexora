//go:build windows

package ipc

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

func defaultWriteHKCUString(subkey, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, subkey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("", value)
}

func defaultReadHKCUString(subkey string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, subkey, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()
	val, _, err := key.GetStringValue("")
	if err != nil {
		return "", err
	}
	return val, nil
}

func defaultDeleteHKCUKey(subkey string) error {
	err := registry.DeleteKey(registry.CURRENT_USER, subkey)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}
