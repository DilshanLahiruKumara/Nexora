package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/daemon"
	"github.com/nexora-dl/nexora/internal/ipc"
)

func stdinIsPipe(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) == 0
}

// isBrowserNativeHostInvocation detects explicit native-host flags as well as
// direct browser invocation (without a .cmd wrapper) passing extension origins
// or Firefox manifest path + add-on ID when stdin is piped.
func isBrowserNativeHostInvocation(args []string, isPipe bool) bool {
	if len(args) == 0 {
		return false
	}
	if args[0] == "--native" || args[0] == "native-host" {
		return true
	}
	if !isPipe {
		return false
	}
	for _, a := range args {
		lower := strings.ToLower(strings.TrimSpace(a))
		if strings.HasPrefix(lower, "chrome-extension://") ||
			strings.HasPrefix(lower, "extension://") ||
			strings.HasPrefix(lower, "moz-extension://") {
			return true
		}
	}
	first := strings.ToLower(strings.TrimSpace(args[0]))
	if strings.HasSuffix(first, ".json") {
		return true
	}
	return false
}

// parseNativeHostArgs extracts optional --pipe / --help flags while cleanly
// ignoring browser-injected positional origins, Firefox manifest paths/IDs,
// and Chromium's --parent-window=<hwnd> argument.
func parseNativeHostArgs(args []string) (pipeName string, help bool, err error) {
	pipeName = ipc.DefaultPipeName()
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		switch {
		case a == "--native" || a == "native-host":
			continue
		case a == "-h" || a == "--help":
			return "", true, nil
		case a == "--pipe" || a == "-pipe":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("missing value for %s", a)
			}
			i++
			pipeName = args[i]
		case strings.HasPrefix(a, "--pipe="):
			pipeName = strings.TrimPrefix(a, "--pipe=")
		case strings.HasPrefix(a, "-pipe="):
			pipeName = strings.TrimPrefix(a, "-pipe=")
		default:
			// Ignore browser-supplied origin, --parent-window=..., manifest.json, and addon IDs.
			continue
		}
	}
	return pipeName, false, nil
}

func runNativeHost(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	pipeName, help, err := parseNativeHostArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "nexora native-host error: %v\n", err)
		return 2
	}
	if help {
		fmt.Fprintln(stderr, "Usage: nexora --native [--pipe <name>]")
		return 0
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	err = ipc.RunNativeHost(ctx, stdin, stdout, ipc.NativeHostOptions{
		PipeName:    pipeName,
		DialTimeout: 2 * time.Second,
		StartupWait: 8 * time.Second,
		StartDaemon: func() error {
			exePath, err := os.Executable()
			if err != nil {
				return err
			}
			return daemon.LaunchDetachedDaemon(exePath, "daemon", "--pipe="+pipeName)
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "nexora native-host error: %v\n", err)
		return 1
	}
	return 0
}
