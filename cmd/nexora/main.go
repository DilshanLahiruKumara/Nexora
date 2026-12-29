package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/netif"
)

var version = "1.5.0"

type probeReport struct {
	Version  string               `json:"version"`
	Active   []dialer.ProbeResult `json:"active"`
	Filtered []netif.Interface    `json:"filtered,omitempty"`
	Warnings []string             `json:"warnings,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if isBrowserNativeHostInvocation(args, stdinIsPipe(os.Stdin)) {
		return runNativeHost(args, os.Stdin, stdout, stderr)
	}
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "probe":
		return runProbe(args[1:], stdout, stderr)
	case "download":
		return runDownload(args[1:], stdout, stderr)
	case "media":
		return runMedia(args[1:], stdout, stderr)
	case "torrent":
		return runTorrent(args[1:], stdout, stderr)
	case "tools":
		return runTools(args[1:], stdout, stderr)
	case "bench":
		return runBench(args[1:], stdout, stderr)
	case "testserver":
		return runTestServer(args[1:], stdout, stderr)
	case "stop-daemon":
		if err := stopDaemon(args[1:]); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	case "daemon":
		return runDaemon(args[1:], stdout, stderr)
	case "ui":
		return runUI(args[1:], stdout, stderr)
	case "--native", "native-host":
		return runNativeHost(args[1:], os.Stdin, stdout, stderr)
	case "install-native-host":
		return runInstallNativeHost(args[1:], stdout, stderr)
	case "uninstall-native-host":
		return runUninstallNativeHost(args[1:], stdout, stderr)
	case "update":
		return runUpdate(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "nexora %s\n", version)
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Nexora - Multi-Network Download Engine (%s)

Usage:
  nexora <command> [flags]

Commands:
  ui                     Start background daemon (if needed) and open the Nexora Desktop UI
  daemon                 Run authenticated localhost background daemon & system tray
  install-native-host    Register HKCU Native Messaging Host for Chrome/Edge/Brave/Vivaldi/Opera/Chromium/Firefox
  uninstall-native-host  Remove HKCU Native Messaging Host registration & wrapper
  native-host (--native) Run stdio-to-Named-Pipe Native Messaging host (used by browsers)
  update                 Check for or install verified GitHub Release updates (check|install)
  probe                  Discover active physical IPv4 interfaces and verify bound egress
  download               Download a URL across active interfaces with crash-safe resume
  media                  Inspect or multi-interface download webpage/HLS/DASH media (probe|download)
  torrent                Manage BitTorrent/Magnet transfers pinned to an unlimited NIC + Kill-Switch
  tools                  Check or install yt-dlp / FFmpeg media sidecars (status|install)
  bench                  Benchmark single/multi-interface throughput & aggregation efficiency
  testserver             Run a local zero-disk synthetic HTTP Range & Chaos test server
  version                Print version information
  help                   Show this help message

Probe Flags:
  --all              Also display filtered/ignored virtual, VPN, and down adapters
  --json             Emit machine-readable JSON output
  --timeout <dur>    Per-interface probe timeout (default 8s)

Download Flags:
  -o, --output <path>       Destination file path (auto-detected if omitted)
  --interfaces <list>       Comma-separated interface names or GUIDs
  --no-metered              Exclude metered / USB-tether interfaces
  --cap <name=size>         Per-interface data cap (repeatable, e.g. Wi-Fi=500MB)
  --limit <name=rate>       Speed limit (repeatable, e.g. Wi-Fi=2MB/s, global=10MB/s)
  --max-conns <n>           Max concurrent workers per interface (default 8)
  --sha256                  Compute and display final SHA-256 (default true)

Bench Flags:
  --size <bytes>            Prefix size per benchmark pass (default 20MB)
  --interfaces <list>       Comma-separated interface names or GUIDs
  --no-metered              Exclude metered / USB-tether interfaces
  --max-conns <n>           Max concurrent workers per interface (default 8)
  --json                    Emit machine-readable JSON scorecard
`, version)
}

func runProbe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showAll := fs.Bool("all", false, "include filtered/ignored adapters")
	jsonOut := fs.Bool("json", false, "output JSON")
	timeout := fs.Duration("timeout", 8*time.Second, "per-interface probe timeout")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	allIfaces, err := netif.DiscoverAllIPv4()
	if err != nil {
		fmt.Fprintf(stderr, "error discovering network interfaces: %v\n", err)
		return 1
	}

	var active []netif.Interface
	var filtered []netif.Interface
	for _, ifc := range allIfaces {
		if ifc.Filtered {
			filtered = append(filtered, ifc)
		} else {
			active = append(active, ifc)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout+2*time.Second)
	defer cancel()

	results := dialer.ProbeAll(ctx, active, *timeout)
	warnings := buildWarnings(allIfaces, active, results)

	report := probeReport{
		Version:  version,
		Active:   results,
		Warnings: warnings,
	}
	if *showAll {
		report.Filtered = filtered
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "error encoding JSON: %v\n", err)
			return 1
		}
		return 0
	}

	renderTextReport(stdout, report, *showAll)
	return 0
}

func buildWarnings(all, active []netif.Interface, results []dialer.ProbeResult) []string {
	var warnings []string

	if len(active) == 0 {
		warnings = append(warnings, "No active physical IPv4 interfaces with a default gateway were detected.")
	} else if len(active) == 1 {
		msg := "Only 1 active physical interface detected; multi-network aggregation requires 2+ independent uplinks."
		if netif.HasDisconnectedWiFi(all) {
			msg += " Disconnected Wi-Fi adapter detected: Windows Connection Manager often drops Wi-Fi when Ethernet or USB tethering connects (disable 'Minimize the number of simultaneous connections' / fMinimizeConnections=0 to keep both active)."
		} else {
			msg += " Tip: if Wi-Fi drops when connecting Ethernet/USB tethering, check Windows Connection Manager's simultaneous-connection policy."
		}
		warnings = append(warnings, msg)
	}

	shared := dialer.DetectSharedPublicIPs(results)
	if len(shared) > 0 {
		ips := make([]string, 0, len(shared))
		for ip := range shared {
			ips = append(ips, ip)
		}
		sort.Strings(ips)
		for _, ip := range ips {
			warnings = append(warnings, fmt.Sprintf(
				"Shared Public IP %s detected on [%s]: interfaces behind the same router/ISP cannot aggregate internet bandwidth.",
				ip, strings.Join(shared[ip], ", "),
			))
		}
	}

	for _, r := range results {
		if r.Error == "" && r.CounterError == "" && !r.CounterVerified {
			warnings = append(warnings, fmt.Sprintf(
				"Interface %q (%d) succeeded HTTP probe but GetIfEntry2Ex reported zero byte delta (Rx=%d, Tx=%d); OS routing may have bypassed this adapter.",
				r.Interface.FriendlyName, r.Interface.IfIndex, r.RxBytesDelta, r.TxBytesDelta,
			))
		}
	}

	return warnings
}

func renderTextReport(w io.Writer, report probeReport, showAll bool) {
	fmt.Fprintf(w, "Nexora Network Probe (%s)\n", report.Version)
	fmt.Fprintf(w, "Active physical IPv4 interfaces: %d\n\n", len(report.Active))

	for i, r := range report.Active {
		ifc := r.Interface
		metered := "no"
		if ifc.LikelyMetered {
			metered = "YES (likely metered)"
		}
		fmt.Fprintf(w, "[%d] %s  (Kind: %s | Index: %d | Metered: %s)\n",
			i+1, ifc.FriendlyName, ifc.Kind, ifc.IfIndex, metered)
		fmt.Fprintf(w, "    Description : %s\n", ifc.Description)
		fmt.Fprintf(w, "    GUID / MAC  : %s  |  %s\n", fallbackDash(ifc.GUID), fallbackDash(ifc.MAC))
		fmt.Fprintf(w, "    Local IPv4  : %s\n", formatIP(ifc.LocalIPv4))
		fmt.Fprintf(w, "    Gateway(s)  : %s\n", formatIPs(ifc.Gateways))
		fmt.Fprintf(w, "    DNS Servers : %s\n", formatIPs(ifc.DNSServers))
		fmt.Fprintf(w, "    Link Speed  : Rx %s / Tx %s\n", formatLinkSpeed(ifc.ReceiveLinkSpeed), formatLinkSpeed(ifc.TransmitLinkSpeed))

		if r.Error != "" {
			fmt.Fprintf(w, "    Probe       : FAILED (%s)\n", r.Error)
		} else {
			fmt.Fprintf(w, "    Public IP   : %s  (RTT: %.2f ms via %s)\n", r.PublicIP, r.RTTMs, r.Endpoint)
		}

		if r.CounterError != "" {
			fmt.Fprintf(w, "    OS Counters : unavailable (%s)\n", r.CounterError)
		} else {
			badge := "UNVERIFIED (zero delta)"
			if r.CounterVerified {
				badge = "VERIFIED via GetIfEntry2Ex"
			}
			fmt.Fprintf(w, "    OS Counters : Rx +%d B / Tx +%d B [%s]\n", r.RxBytesDelta, r.TxBytesDelta, badge)
		}
		fmt.Fprintln(w)
	}

	if showAll {
		fmt.Fprintf(w, "Filtered / Ignored adapters: %d\n", len(report.Filtered))
		for _, ifc := range report.Filtered {
			fmt.Fprintf(w, "  - %-28s (Index: %-3d | Kind: %-10s | Up: %-5v) -> %s [%s]\n",
				ifc.FriendlyName, ifc.IfIndex, ifc.Kind, ifc.IsUp, ifc.FilterReason, ifc.Description)
		}
		fmt.Fprintln(w)
	}

	if len(report.Warnings) > 0 {
		fmt.Fprintln(w, "Warnings:")
		for _, warn := range report.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warn)
		}
	}
}

func formatIP(ip net.IP) string {
	if ip == nil {
		return "-"
	}
	return ip.String()
}

func formatIPs(ips []net.IP) string {
	if len(ips) == 0 {
		return "(none; fallback 1.1.1.1, 8.8.8.8)"
	}
	parts := make([]string, len(ips))
	for i, ip := range ips {
		parts[i] = ip.String()
	}
	return strings.Join(parts, ", ")
}

func formatLinkSpeed(bps uint64) string {
	if bps == 0 {
		return "unknown"
	}
	const (
		gbps = 1_000_000_000
		mbps = 1_000_000
		kbps = 1_000
	)
	switch {
	case bps >= gbps:
		return fmt.Sprintf("%.2f Gbps", float64(bps)/gbps)
	case bps >= mbps:
		return fmt.Sprintf("%.1f Mbps", float64(bps)/mbps)
	case bps >= kbps:
		return fmt.Sprintf("%.1f Kbps", float64(bps)/kbps)
	default:
		return fmt.Sprintf("%d bps", bps)
	}
}

func fallbackDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
