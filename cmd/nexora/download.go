package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
)

func runDownload(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		outputShort string
		outputLong  string
		ifacesFlag  string
		noMetered   bool
		maxConns    int
		computeSHA  bool
		capFlags    stringSliceFlag
		limitFlags  stringSliceFlag
	)

	fs.StringVar(&outputShort, "o", "", "output file path")
	fs.StringVar(&outputLong, "output", "", "output file path")
	fs.StringVar(&ifacesFlag, "interfaces", "", "comma-separated interface names or GUIDs")
	fs.BoolVar(&noMetered, "no-metered", false, "exclude metered/USB-tether interfaces")
	fs.Var(&capFlags, "cap", "per-interface data cap (e.g. --cap \"Wi-Fi=500MB\")")
	fs.Var(&limitFlags, "limit", "per-interface or global speed limit (e.g. --limit \"Wi-Fi=2MB/s\", --limit \"global=10MB/s\")")
	fs.IntVar(&maxConns, "max-conns", 8, "max concurrent workers per interface")
	fs.BoolVar(&computeSHA, "sha256", true, "compute and verify final SHA-256")

	reordered := reorderArgs(args, map[string]bool{
		"no-metered": true,
		"sha256":     true,
		"h":          true,
		"help":       true,
	})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "error: missing download URL")
		fmt.Fprintln(stderr, "usage: nexora download <url> [-o path] [--interfaces ...] [--no-metered] [--cap name=size] [--limit name=rate] [--max-conns n] [--sha256]")
		return 2
	}
	rawURL := fs.Arg(0)

	outputPath := outputLong
	if outputPath == "" {
		outputPath = outputShort
	}

	capsByKey, err := parseCapFlags(capFlags)
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid --cap flag: %v\n", err)
		return 2
	}
	limitsByKey, globalLimit, err := parseLimitFlags(limitFlags)
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid --limit flag: %v\n", err)
		return 2
	}

	active, err := netif.DiscoverActiveIPv4()
	if err != nil {
		fmt.Fprintf(stderr, "error discovering interfaces: %v\n", err)
		return 1
	}

	selected := filterSelectedInterfaces(active, ifacesFlag, noMetered)
	if len(selected) == 0 {
		fmt.Fprintln(stderr, "error: no eligible active physical IPv4 interfaces found")
		return 1
	}

	// Probe selected interfaces concurrently to verify real egress and prevent
	// duplicate downloads over two interfaces sharing the same router/public IP.
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 6*time.Second)
	probeResults := dialer.ProbeAll(probeCtx, selected, 5*time.Second)
	probeCancel()

	selected = deduplicateSharedIPs(selected, probeResults, stderr)
	if len(selected) == 0 {
		fmt.Fprintln(stderr, "error: no usable interfaces remaining after validation")
		return 1
	}

	specs := make([]engine.InterfaceSpec, 0, len(selected))
	for _, ifc := range selected {
		specs = append(specs, engine.InterfaceSpec{
			Interface:            ifc,
			CapBytes:             lookupPolicyValue(capsByKey, ifc),
			RateLimitBytesPerSec: lookupPolicyValue(limitsByKey, ifc),
		})
	}

	sigCtx, sigCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	mon := netif.NewMonitor(netif.MonitorOptions{
		PollInterval: 2 * time.Second,
		ProbeFunc: func(pCtx context.Context, ifc netif.Interface) error {
			res := dialer.ProbeInterface(pCtx, ifc, 3*time.Second)
			if res.Error != "" {
				return errors.New(res.Error)
			}
			return nil
		},
	})
	if err := mon.Start(sigCtx); err != nil {
		fmt.Fprintf(stderr, "warning: dynamic interface monitor disabled (%v)\n", err)
		mon = nil
	} else {
		defer mon.Close()
	}

	renderer := newDownloadRenderer(stdout)
	fmt.Fprintf(stdout, "Starting download via %d interface(s):\n", len(specs))
	for _, sp := range specs {
		capStr := "unlimited"
		if sp.CapBytes > 0 {
			capStr = formatBytes(sp.CapBytes)
		}
		fmt.Fprintf(stdout, "  - %s (%s, %s, cap=%s)\n", sp.Interface.FriendlyName, sp.Interface.Kind, sp.Interface.LocalIPv4, capStr)
	}
	fmt.Fprintln(stdout)

	res, err := engine.Download(sigCtx, engine.Config{
		URL:              rawURL,
		OutputPath:       outputPath,
		Interfaces:       specs,
		GlobalLimitBps:   globalLimit,
		MaxConnsPerIface: maxConns,
		ComputeSHA256:    computeSHA,
		Monitor:          mon,
		OnProgress:       renderer.Update,
	})
	renderer.Finish()

	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(stderr, "\nDownload paused safely. Verified blocks have been flushed to disk & SQLite WAL; re-run the same command to resume.")
			return 130
		}
		fmt.Fprintf(stderr, "\nDownload failed: %v\n", err)
		return 1
	}

	printCompletionSummary(stdout, res)
	return 0
}

func parseCapFlags(vals []string) (map[string]int64, error) {
	out := make(map[string]int64)
	for _, raw := range vals {
		k, v, err := parseKeyValueArg(raw)
		if err != nil {
			return nil, err
		}
		sz, err := ParseByteSize(v)
		if err != nil {
			return nil, err
		}
		out[strings.ToLower(k)] = sz
	}
	return out, nil
}

func parseLimitFlags(vals []string) (map[string]int64, int64, error) {
	out := make(map[string]int64)
	var globalLimit int64
	for _, raw := range vals {
		k, v, err := parseKeyValueArg(raw)
		if err != nil {
			return nil, 0, err
		}
		rate, err := ParseRate(v)
		if err != nil {
			return nil, 0, err
		}
		kl := strings.ToLower(k)
		if kl == "global" || kl == "all" {
			globalLimit = rate
			continue
		}
		out[kl] = rate
	}
	return out, globalLimit, nil
}

func lookupPolicyValue(m map[string]int64, ifc netif.Interface) int64 {
	for _, key := range []string{
		strings.ToLower(ifc.FriendlyName),
		strings.ToLower(ifc.GUID),
		strings.ToLower(ifc.StableID()),
		strings.ToLower(ifc.MAC),
	} {
		if key != "" {
			if v, ok := m[key]; ok {
				return v
			}
		}
	}
	return 0
}

func filterSelectedInterfaces(active []netif.Interface, allowCSV string, noMetered bool) []netif.Interface {
	var allow map[string]struct{}
	if strings.TrimSpace(allowCSV) != "" {
		allow = make(map[string]struct{})
		for _, part := range strings.Split(allowCSV, ",") {
			t := strings.ToLower(strings.TrimSpace(part))
			if t != "" {
				allow[t] = struct{}{}
			}
		}
	}

	var out []netif.Interface
	for _, ifc := range active {
		if noMetered && ifc.LikelyMetered {
			continue
		}
		if allow != nil {
			_, okName := allow[strings.ToLower(ifc.FriendlyName)]
			_, okGUID := allow[strings.ToLower(ifc.GUID)]
			_, okStable := allow[strings.ToLower(ifc.StableID())]
			if !okName && !okGUID && !okStable {
				continue
			}
		}
		out = append(out, ifc)
	}
	return out
}

func deduplicateSharedIPs(selected []netif.Interface, results []dialer.ProbeResult, stderr io.Writer) []netif.Interface {
	if len(selected) <= 1 {
		return selected
	}
	shared := dialer.DetectSharedPublicIPs(results)
	if len(shared) == 0 {
		return selected
	}

	seenPublicIP := make(map[string]string)
	var kept []netif.Interface
	for _, r := range results {
		if r.PublicIP == "" {
			kept = append(kept, r.Interface)
			continue
		}
		if owner, dup := seenPublicIP[r.PublicIP]; dup {
			fmt.Fprintf(stderr, "warning: skipping %q (%s) because it shares Public IP %s with %q (cannot aggregate same ISP/router)\n",
				r.Interface.FriendlyName, r.Interface.LocalIPv4, r.PublicIP, owner)
			continue
		}
		seenPublicIP[r.PublicIP] = r.Interface.FriendlyName
		kept = append(kept, r.Interface)
	}
	return kept
}

type downloadRenderer struct {
	w         io.Writer
	isTTY     bool
	mu        sync.Mutex
	lastLines int
	lastDraw  time.Time
}

func newDownloadRenderer(w io.Writer) *downloadRenderer {
	isTTY := false
	if f, ok := w.(*os.File); ok {
		if fi, err := f.Stat(); err == nil {
			isTTY = (fi.Mode() & os.ModeCharDevice) != 0
		}
	}
	return &downloadRenderer{w: w, isTTY: isTTY}
}

func (r *downloadRenderer) Update(snap engine.ProgressSnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()

	minInterval := 500 * time.Millisecond
	if !r.isTTY {
		minInterval = 1 * time.Second
	}
	if time.Since(r.lastDraw) < minInterval && snap.DownloadedBytes < snap.TotalSize {
		return
	}
	r.lastDraw = time.Now()

	pct := 0.0
	if snap.TotalSize > 0 {
		pct = (float64(snap.DownloadedBytes) / float64(snap.TotalSize)) * 100.0
	}

	if !r.isTTY {
		fmt.Fprintf(r.w, "[%5.1f%%] %s / %s | %s/s | ETA %s | Steals: %d\n",
			pct,
			formatBytes(snap.DownloadedBytes),
			formatTotalSize(snap.TotalSize),
			formatBytes(int64(snap.SpeedBps)),
			formatDuration(snap.ETASeconds),
			snap.TotalSteals,
		)
		return
	}

	var sb strings.Builder
	if r.lastLines > 0 {
		fmt.Fprintf(&sb, "\x1b[%dA\x1b[J", r.lastLines)
	}

	lines := 0
	totalStr := formatTotalSize(snap.TotalSize)
	fmt.Fprintf(&sb, "File: %s (%s)\n", snap.Filename, totalStr)
	lines++

	mode := "Multi-Interface"
	if snap.SingleStreamFallback {
		mode = "Single-Stream Fallback"
	}
	fmt.Fprintf(&sb, "Progress: %5.1f%% (%s / %s) | Speed: %s/s | ETA: %s | Mode: %s\n",
		pct, formatBytes(snap.DownloadedBytes), totalStr,
		formatBytes(int64(snap.SpeedBps)), formatDuration(snap.ETASeconds), mode)
	lines++

	if !snap.SingleStreamFallback {
		fmt.Fprintf(&sb, "Window: [%s .. %s] | Tail Steals: %d\n",
			formatBytes(snap.FrontierOffset), formatBytes(snap.WindowEndOffset), snap.TotalSteals)
		lines++
	}

	fmt.Fprintf(&sb, "  %-18s %-10s %-8s %-12s %-20s %s\n",
		"Interface", "Status", "Workers", "Speed", "Downloaded / Cap", "Steals")
	lines++

	for _, ifc := range snap.Interfaces {
		capPart := "unlim"
		if ifc.CapBytes > 0 {
			capPart = formatBytes(ifc.CapBytes)
		}
		dlCap := fmt.Sprintf("%s / %s", formatBytes(ifc.DownloadedBytes), capPart)
		workers := fmt.Sprintf("%d/%d", ifc.ActiveWorkers, ifc.TargetWorkers)
		fmt.Fprintf(&sb, "  %-18s %-10s %-8s %-12s %-20s %d\n",
			truncateName(ifc.Name, 18), ifc.Status, workers,
			formatBytes(int64(ifc.SpeedBps))+"/s", dlCap, ifc.Steals)
		lines++
	}

	fmt.Fprint(r.w, sb.String())
	r.lastLines = lines
}

func (r *downloadRenderer) Finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isTTY && r.lastLines > 0 {
		fmt.Fprintln(r.w)
	}
}

func printCompletionSummary(w io.Writer, res *engine.Result) {
	fmt.Fprintln(w, "Download Complete!")
	fmt.Fprintf(w, "  Saved To   : %s\n", res.FinalPath)
	fmt.Fprintf(w, "  Size       : %s (%d bytes)\n", formatBytes(res.TotalSize), res.TotalSize)
	if res.ResumedBytes > 0 {
		fmt.Fprintf(w, "  Resumed    : %s\n", formatBytes(res.ResumedBytes))
	}
	fmt.Fprintf(w, "  Elapsed    : %s (Avg Speed: %s/s)\n", res.Elapsed.Round(time.Millisecond), formatBytes(int64(res.AverageBps)))
	if res.SingleStreamFallback {
		fmt.Fprintln(w, "  Mode       : Single-Stream Fallback (server did not support Range)")
	} else {
		fmt.Fprintf(w, "  Tail Steals: %d\n", res.TotalSteals)
	}

	if len(res.PerInterfaceBytes) > 0 {
		fmt.Fprintln(w, "  Interface Share:")
		var sessionSum int64
		for _, b := range res.PerInterfaceBytes {
			sessionSum += b
		}
		for id, b := range res.PerInterfaceBytes {
			name := res.PerInterfaceNames[id]
			if name == "" {
				name = id
			}
			pct := 0.0
			if sessionSum > 0 {
				pct = (float64(b) / float64(sessionSum)) * 100.0
			}
			fmt.Fprintf(w, "    - %-20s %10s (%5.1f%%)\n", name, formatBytes(b), pct)
		}
	}

	if res.SHA256 != "" {
		fmt.Fprintf(w, "  SHA-256    : %s\n", res.SHA256)
	}
}

// formatBytes renders a size with a 1024 divisor and B/KB/MB/GB/TB labels
// (Windows Explorer convention). Trailing zeros are stripped.
func formatBytes(b int64) string {
	if b < 0 {
		return "unknown"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, i := float64(b), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	r := roundUnit(v, i)
	if r >= 1024 && i < len(units)-1 {
		i++
		r = roundUnit(r/1024, i)
	}
	return strconv.FormatFloat(r, 'f', -1, 64) + " " + units[i]
}

func roundUnit(v float64, unit int) float64 {
	scale := 100.0
	switch {
	case unit == 0 || v >= 100:
		scale = 1
	case v >= 10:
		scale = 10
	}
	return math.Round(v*scale) / scale
}

func formatTotalSize(b int64) string {
	if b < 0 {
		return "unknown"
	}
	return formatBytes(b)
}

func formatDuration(sec float64) string {
	if sec <= 0 {
		return "--"
	}
	d := time.Duration(sec * float64(time.Second)).Round(time.Second)
	return d.String()
}

func truncateName(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}
