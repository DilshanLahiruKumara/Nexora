package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nexora-dl/nexora/internal/ipc"
)

func runInstallNativeHost(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install-native-host", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		chromeID     = fs.String("chrome-id", "", "Chrome unpacked or store extension ID / origin")
		edgeID       = fs.String("edge-id", "", "Edge unpacked or store extension ID / origin")
		braveID      = fs.String("brave-id", "", "Brave extension ID / origin")
		vivaldiID    = fs.String("vivaldi-id", "", "Vivaldi extension ID / origin")
		operaID      = fs.String("opera-id", "", "Opera extension ID / origin")
		firefoxID    = fs.String("firefox-id", "", "Additional Firefox add-on ID")
		extraOrigins = fs.String("extra-origins", "", "Comma-separated extra extension IDs or origins")
		exePath      = fs.String("exe", "", "Path to nexora.exe (defaults to current executable)")
		auto         = fs.Bool("auto", false, "Register all 7 supported browsers while preserving existing extension IDs")
		allBrowsers  = fs.Bool("all-browsers", true, "Register all 7 supported Windows browsers in HKCU")
		statusOnly   = fs.Bool("status", false, "Print native messaging registration status without modifying registry")
		asJSON       = fs.Bool("json", false, "Emit JSON output")
	)

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *statusOnly {
		status, err := ipc.GetNativeHostStatus(ipc.InstallOptions{})
		if err != nil {
			fmt.Fprintf(stderr, "error reading native host status: %v\n", err)
			return 1
		}
		return printNativeHostStatus(stdout, status, *asJSON)
	}

	opts := ipc.InstallOptions{
		ExePath:   strings.TrimSpace(*exePath),
		ChromeID:  strings.TrimSpace(*chromeID),
		EdgeID:    strings.TrimSpace(*edgeID),
		BraveID:   strings.TrimSpace(*braveID),
		VivaldiID: strings.TrimSpace(*vivaldiID),
		OperaID:   strings.TrimSpace(*operaID),
		Auto:      *auto || *allBrowsers,
	}
	if strings.TrimSpace(*firefoxID) != "" {
		opts.FirefoxIDs = splitCSV(*firefoxID)
	}
	if strings.TrimSpace(*extraOrigins) != "" {
		opts.ExtraOrigins = splitCSV(*extraOrigins)
	}

	if opts.ExePath == "" {
		if exe, err := os.Executable(); err == nil {
			opts.ExePath = exe
		}
	}

	status, err := ipc.InstallNativeHost(opts)
	if err != nil {
		fmt.Fprintf(stderr, "error installing native host: %v\n", err)
		return 1
	}
	return printNativeHostStatus(stdout, status, *asJSON)
}

func runUninstallNativeHost(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("uninstall-native-host", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if err := ipc.UninstallNativeHost(ipc.InstallOptions{}); err != nil {
		fmt.Fprintf(stderr, "error uninstalling native host: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Removed Nexora Native Messaging host registration for all 7 supported browsers (HKCU).")
	return 0
}

func printNativeHostStatus(stdout io.Writer, status ipc.NativeHostStatus, asJSON bool) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(status)
		return 0
	}
	hostExe := status.ExePath
	if hostExe == "" {
		hostExe = status.WrapperPath
	}
	fmt.Fprintf(stdout, "Native Host Dir : %s\n", status.HostDir)
	fmt.Fprintf(stdout, "Host Executable : %s\n", hostExe)
	fmt.Fprintf(stdout, "Chromium Origins: %v\n", status.RegisteredOrigins.ChromiumOrigins)
	fmt.Fprintf(stdout, "Edge Origins    : %v\n", status.RegisteredOrigins.EdgeOrigins)
	fmt.Fprintf(stdout, "Firefox IDs     : %v\n", status.RegisteredOrigins.FirefoxIDs)
	fmt.Fprintln(stdout, "Browsers (HKCU):")
	for _, b := range status.Browsers {
		state := "NOT REGISTERED"
		if b.Registered && b.PointsToHost && b.ManifestExists {
			state = "OK"
		} else if b.Registered {
			state = "STALE"
		}
		fmt.Fprintf(stdout, "  %-16s [%-14s] %s\n", b.Name, state, b.RegistryKey)
	}
	return 0
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
