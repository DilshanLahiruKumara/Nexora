//go:build !windows

package daemon

// SetRunOnStartup is a no-op on non-Windows platforms in V1.0.
func SetRunOnStartup(enabled bool, nexoraExePath string) error {
	return nil
}

// IsRunOnStartupEnabled reports false on non-Windows platforms in V1.0.
func IsRunOnStartupEnabled() bool {
	return false
}
