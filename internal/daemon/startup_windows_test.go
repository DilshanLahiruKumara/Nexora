//go:build windows

package daemon

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestStartupRegistryHelper(t *testing.T) {
	testKey := fmt.Sprintf(`Software\NexoraTestStartup_%d`, os.Getpid())
	defer func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, testKey)
	}()

	const valueName = "NexoraTest"
	const cmdLine = `"C:\Program Files\Nexora\nexora.exe" daemon`

	enabled, got, err := IsRunOnStartupEnabledInKey(testKey, valueName)
	if err != nil {
		t.Fatalf("initial check failed: %v", err)
	}
	if enabled || got != "" {
		t.Fatalf("expected disabled initially, got enabled=%v cmd=%q", enabled, got)
	}

	if err := SetRunOnStartupInKey(testKey, valueName, cmdLine, true); err != nil {
		t.Fatalf("enable startup failed: %v", err)
	}

	enabled, got, err = IsRunOnStartupEnabledInKey(testKey, valueName)
	if err != nil {
		t.Fatalf("post-enable check failed: %v", err)
	}
	if !enabled || got != cmdLine {
		t.Fatalf("expected enabled=%q, got enabled=%v val=%q", cmdLine, enabled, got)
	}

	if err := SetRunOnStartupInKey(testKey, valueName, "", false); err != nil {
		t.Fatalf("disable startup failed: %v", err)
	}

	enabled, got, err = IsRunOnStartupEnabledInKey(testKey, valueName)
	if err != nil {
		t.Fatalf("post-disable check failed: %v", err)
	}
	if enabled || got != "" {
		t.Fatalf("expected disabled after delete, got enabled=%v val=%q", enabled, got)
	}

	// Idempotent second disable must succeed cleanly without error.
	if err := SetRunOnStartupInKey(testKey, valueName, "", false); err != nil {
		t.Fatalf("idempotent second disable failed: %v", err)
	}
}
