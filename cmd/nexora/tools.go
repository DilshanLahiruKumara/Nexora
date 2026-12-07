package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/nexora-dl/nexora/internal/media"
)

func runTools(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: nexora tools <status|install> [flags]")
		return 2
	}
	switch args[0] {
	case "status":
		return runToolsStatus(args[1:], stdout, stderr)
	case "install":
		return runToolsInstall(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown tools subcommand %q\n", args[0])
		return 2
	}
}

func runToolsStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tools status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rep := media.CheckToolsStatus(ctx)

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return 0
	}

	fmt.Fprintf(stdout, "Nexora Sidecar Directory: %s\n", rep.LocalBinDir)
	for _, t := range rep.Tools {
		if t.Available {
			fmt.Fprintf(stdout, "  [OK]      %-8s %s (%s)\n", t.Name, t.Path, t.Version)
		} else {
			fmt.Fprintf(stdout, "  [MISSING] %-8s not found in %s or PATH\n", t.Name, rep.LocalBinDir)
		}
	}
	if !rep.Ready {
		fmt.Fprintf(stdout, "\nInstall missing media sidecars cleanly via:\n  %s\n", rep.WingetHint)
	}
	return 0
}

func runToolsInstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tools install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	err := media.InstallTools(ctx, nil, media.LocalBinDir(), func(line string) {
		fmt.Fprintln(stdout, line)
	})
	if err != nil {
		fmt.Fprintf(stderr, "error installing tools: %v\n", err)
		return 1
	}
	return 0
}
