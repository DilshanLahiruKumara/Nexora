package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/daemon"
	"github.com/nexora-dl/nexora/internal/ipc"
)

func runNativeHost(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("native-host", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var pipeName string
	fs.StringVar(&pipeName, "pipe", ipc.DefaultPipeName(), "Windows Named Pipe path for the Nexora daemon")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	// Browsers pass origin/manifest arguments positionally after the binary/script; ignore them cleanly.

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	err := ipc.RunNativeHost(ctx, stdin, stdout, ipc.NativeHostOptions{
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
