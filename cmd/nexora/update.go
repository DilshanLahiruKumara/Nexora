package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/updater"
)

func runUpdate(args []string, stdout, stderr io.Writer) int {
	sub := "check"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(rest); err != nil {
		return 2
	}

	upd := updater.NewManager(updater.Config{
		CurrentVersion: version,
		ClientFactory: func(timeout time.Duration) (*http.Client, error) {
			all, _ := netif.DiscoverAllIPv4()
			active, _ := netif.DiscoverActiveIPv4()
			dec := dialer.ResolveAutoRouting(all, active, dialer.EffectiveSystemProxyURL())
			return dialer.NewRoutedHTTPClient(dialer.RoutingConfig{Mode: dec.EffectiveMode}, timeout)
		},
	})

	switch sub {
	case "check", "status":
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		st, err := upd.CheckForUpdate(ctx)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(st)
			if err != nil {
				return 1
			}
			return 0
		}
		if err != nil {
			fmt.Fprintf(stderr, "update check failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Current Version : v%s (%s)\n", st.CurrentVersion, st.InstallKind)
		fmt.Fprintf(stdout, "Latest Release  : v%s\n", st.LatestVersion)
		if st.UpdateAvailable {
			fmt.Fprintf(stdout, "Status          : UPDATE AVAILABLE (%s)\n", st.AssetName)
			if st.ExpectedSHA256 != "" {
				fmt.Fprintf(stdout, "Expected SHA-256: %s\n", st.ExpectedSHA256)
			}
			fmt.Fprintf(stdout, "Release URL     : %s\n", st.ReleaseURL)
			fmt.Fprintln(stdout, "Run `nexora update install` to download, verify SHA-256, and apply.")
		} else {
			fmt.Fprintln(stdout, "Status          : Up to date.")
		}
		return 0

	case "install":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		st, err := upd.CheckForUpdate(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "update check failed: %v\n", err)
			return 1
		}
		if !st.UpdateAvailable {
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(st)
			} else {
				fmt.Fprintf(stdout, "Nexora v%s is already up to date (latest v%s).\n", st.CurrentVersion, st.LatestVersion)
			}
			return 0
		}
		if !*asJSON {
			fmt.Fprintf(stdout, "Downloading %s (v%s)...\n", st.AssetName, st.LatestVersion)
		}
		st, err = upd.DownloadUpdate(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "update download/verification failed: %v\n", err)
			return 1
		}
		if !*asJSON {
			fmt.Fprintf(stdout, "Verified SHA-256: %s\n", st.VerifiedSHA256)
		}
		st, err = upd.ApplyUpdate(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "error applying update: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(st)
		} else {
			fmt.Fprintln(stdout, "Installer launched silently; Nexora will restart cleanly once complete.")
		}
		return 0

	default:
		fmt.Fprintf(stderr, "unknown update subcommand %q (expected check|install)\n", sub)
		return 2
	}
}
