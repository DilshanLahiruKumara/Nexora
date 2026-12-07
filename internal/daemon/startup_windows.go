//go:build windows

package daemon

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	startupRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	startupValueName  = "Nexora"
)

// SetRunOnStartupInKey writes or removes an HKCU Run entry in an arbitrary
// HKCU subkey (isolated subkeys are used by unit tests).
func SetRunOnStartupInKey(subKey, valueName, commandLine string, enabled bool) error {
	if enabled {
		if strings.TrimSpace(commandLine) == "" {
			return fmt.Errorf("startup command line cannot be empty")
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, subKey, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("open startup registry key: %w", err)
		}
		defer k.Close()
		if err := k.SetStringValue(valueName, commandLine); err != nil {
			return fmt.Errorf("write startup registry value: %w", err)
		}
		return nil
	}

	k, err := registry.OpenKey(registry.CURRENT_USER, subKey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("open startup registry key for removal: %w", err)
	}
	defer k.Close()

	if err := k.DeleteValue(valueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("delete startup registry value: %w", err)
	}
	return nil
}

// IsRunOnStartupEnabledInKey checks whether valueName exists under the given
// HKCU subkey and returns its command line.
func IsRunOnStartupEnabledInKey(subKey, valueName string) (bool, string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, subKey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, "", nil
		}
		return false, "", err
	}
	defer k.Close()

	val, _, err := k.GetStringValue(valueName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, "", nil
		}
		return false, "", err
	}
	return strings.TrimSpace(val) != "", val, nil
}

// SetRunOnStartup configures zero-admin Windows startup via HKCU Run.
func SetRunOnStartup(enabled bool, nexoraExePath string) error {
	cmdLine := fmt.Sprintf(`"%s" daemon`, strings.TrimSpace(nexoraExePath))
	if strings.TrimSpace(nexoraExePath) == "" {
		cmdLine = ""
	}
	return SetRunOnStartupInKey(startupRunKeyPath, startupValueName, cmdLine, enabled)
}

// IsRunOnStartupEnabled reports whether HKCU Run contains a Nexora entry.
func IsRunOnStartupEnabled() bool {
	ok, _, err := IsRunOnStartupEnabledInKey(startupRunKeyPath, startupValueName)
	return err == nil && ok
}
