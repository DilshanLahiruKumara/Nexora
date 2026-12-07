package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
)

type ifaceBenchResult struct {
	Name            string  `json:"name"`
	Kind            string  `json:"kind"`
	IfIndex         uint32  `json:"if_index"`
	PublicIP        string  `json:"public_ip,omitempty"`
	SoloBps         float64 `json:"solo_bps,omitempty"`
	CombinedBytes   int64   `json:"combined_bytes"`
	OSRxBytesDelta  uint64  `json:"os_rx_bytes_delta"`
	OSTxBytesDelta  uint64  `json:"os_tx_bytes_delta"`
	CounterVerified bool    `json:"counter_verified"`
}

type benchReport struct {
	Version                  string             `json:"version"`
	URL                      string             `json:"url"`
	Mode                     string             `json:"mode"`
	TargetBytes              int64              `json:"target_bytes"`
	SingleStreamFallback     bool               `json:"single_stream_fallback"`
	SingleConnBps            float64            `json:"single_conn_bps,omitempty"`
	MultiConnBps             float64            `json:"multi_conn_bps,omitempty"`
	SpeedupRatio             float64            `json:"speedup_ratio,omitempty"`
	SumSoloBps               float64            `json:"sum_solo_bps,omitempty"`
	CombinedBps              float64            `json:"combined_bps,omitempty"`
	AggregationEfficiencyPct float64            `json:"aggregation_efficiency_pct,omitempty"`
	PeakHeapMiB              float64            `json:"peak_heap_mib"`
	SHA256                   string             `json:"sha256,omitempty"`
	SHA256Verified           bool               `json:"sha256_verified"`
	Interfaces               []ifaceBenchResult `json:"interfaces"`
	Notes                    []string           `json:"notes,omitempty"`
}

func runBench(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		sizeStr    string
		ifacesFlag string
		noMetered  bool
		maxConns   int
		jsonOut    bool
	)

	fs.StringVar(&sizeStr, "size", "20MB", "prefix byte size per benchmark pass (for ranged URLs)")
	fs.StringVar(&ifacesFlag, "interfaces", "", "comma-separated interface names or GUIDs")
	fs.BoolVar(&noMetered, "no-metered", false, "exclude metered/USB-tether interfaces")
	fs.IntVar(&maxConns, "max-conns", 8, "max concurrent workers per interface")
	fs.BoolVar(&jsonOut, "json", false, "emit machine-readable JSON scorecard")

	reordered := reorderArgs(args, map[string]bool{
		"no-metered": true,
		"json":       true,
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
		fmt.Fprintln(stderr, "error: missing benchmark URL")
		fmt.Fprintln(stderr, "usage: nexora bench <url> [--size 20MB] [--interfaces ...] [--no-metered] [--max-conns 8] [--json]")
		return 2
	}
	rawURL := fs.Arg(0)

	targetBytes, err := ParseByteSize(sizeStr)
	if err != nil || targetBytes <= 0 {
		fmt.Fprintf(stderr, "error: invalid --size %q\n", sizeStr)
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

	probeCtx, probeCancel := context.WithTimeout(context.Background(), 6*time.Second)
	probeResults := dialer.ProbeAll(probeCtx, selected, 5*time.Second)
	probeCancel()

	publicIPByID := make(map[string]string, len(probeResults))
	for _, pr := range probeResults {
		if pr.PublicIP != "" {
			publicIPByID[pr.Interface.StableID()] = pr.PublicIP
		}
	}
	selected = deduplicateSharedIPs(selected, probeResults, stderr)

	benchDir, err := os.MkdirTemp("", "nexora-bench-*")
	if err != nil {
		fmt.Fprintf(stderr, "error creating temp bench dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(benchDir)

	sigCtx, sigCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	report := benchReport{
		Version:     version,
		URL:         rawURL,
		TargetBytes: targetBytes,
	}

	if len(selected) == 1 {
		ifc := selected[0]
		spec := []engine.InterfaceSpec{{Interface: ifc}}

		if !jsonOut {
			fmt.Fprintf(stdout, "Nexora Benchmark (%s)\n", version)
			fmt.Fprintf(stdout, "Single active interface %q (%s) -> comparing 1-conn vs %d-conn ranged throughput (%s)...\n",
				ifc.FriendlyName, ifc.LocalIPv4, maxConns, formatBytes(targetBytes))
		}

		res1, err := engine.Download(sigCtx, engine.Config{
			URL:              rawURL,
			OutputPath:       filepath.Join(benchDir, "solo_1conn.bin"),
			Interfaces:       spec,
			MaxConnsPerIface: 1,
			MaxBytes:         targetBytes,
			ComputeSHA256:    true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "benchmark 1-conn pass failed: %v\n", err)
			return 1
		}

		before, beforeErr := netif.ReadInterfaceBytes(ifc.IfIndex)
		resMulti, err := engine.Download(sigCtx, engine.Config{
			URL:              rawURL,
			OutputPath:       filepath.Join(benchDir, "solo_multi.bin"),
			Interfaces:       spec,
			MaxConnsPerIface: maxConns,
			MaxBytes:         targetBytes,
			ComputeSHA256:    true,
		})
		after, afterErr := netif.ReadInterfaceBytes(ifc.IfIndex)
		if err != nil {
			fmt.Fprintf(stderr, "benchmark multi-conn pass failed: %v\n", err)
			return 1
		}

		var rxDelta, txDelta uint64
		verified := false
		if beforeErr == nil && afterErr == nil {
			d := netif.CounterDelta(before, after)
			rxDelta, txDelta = d.RxBytes, d.TxBytes
			verified = d.RxBytes > 0 && d.TxBytes > 0
		}

		speedup := 0.0
		if res1.AverageBps > 0 {
			speedup = resMulti.AverageBps / res1.AverageBps
		}
		peakHeap := maxUint64(res1.PeakHeapAllocBytes, resMulti.PeakHeapAllocBytes)

		report.Mode = "single-interface-scaling"
		report.TargetBytes = resMulti.TotalSize
		report.SingleStreamFallback = resMulti.SingleStreamFallback
		report.SingleConnBps = res1.AverageBps
		report.MultiConnBps = resMulti.AverageBps
		report.SpeedupRatio = speedup
		report.PeakHeapMiB = float64(peakHeap) / (1024 * 1024)
		report.SHA256 = resMulti.SHA256
		report.SHA256Verified = res1.SHA256 != "" && res1.SHA256 == resMulti.SHA256
		report.Interfaces = []ifaceBenchResult{{
			Name:            ifc.FriendlyName,
			Kind:            string(ifc.Kind),
			IfIndex:         ifc.IfIndex,
			PublicIP:        publicIPByID[ifc.StableID()],
			SoloBps:         resMulti.AverageBps,
			CombinedBytes:   resMulti.DownloadedBytes,
			OSRxBytesDelta:  rxDelta,
			OSTxBytesDelta:  txDelta,
			CounterVerified: verified,
		}}
		report.Notes = append(report.Notes, "Only 1 distinct-IP interface active; connect a second independent uplink (e.g. Ethernet + USB Tether) to measure full multi-NIC aggregation efficiency.")
		if resMulti.SingleStreamFallback {
			report.Notes = append(report.Notes, "Target server did not support HTTP Range requests; benchmark ran in single-stream fallback mode.")
		}
	} else {
		if !jsonOut {
			fmt.Fprintf(stdout, "Nexora Multi-NIC Benchmark (%s)\n", version)
			fmt.Fprintf(stdout, "Running solo passes across %d distinct-IP interfaces (%s each), then combined pass...\n",
				len(selected), formatBytes(targetBytes))
		}

		soloBps := make(map[string]float64, len(selected))
		var sumSolo float64
		var expectedSHA string
		var peakHeap uint64

		for i, ifc := range selected {
			r, err := engine.Download(sigCtx, engine.Config{
				URL:              rawURL,
				OutputPath:       filepath.Join(benchDir, fmt.Sprintf("solo_%d.bin", i)),
				Interfaces:       []engine.InterfaceSpec{{Interface: ifc}},
				MaxConnsPerIface: maxConns,
				MaxBytes:         targetBytes,
				ComputeSHA256:    true,
			})
			if err != nil {
				fmt.Fprintf(stderr, "solo benchmark for %q failed: %v\n", ifc.FriendlyName, err)
				return 1
			}
			soloBps[ifc.StableID()] = r.AverageBps
			sumSolo += r.AverageBps
			if expectedSHA == "" {
				expectedSHA = r.SHA256
			}
			peakHeap = maxUint64(peakHeap, r.PeakHeapAllocBytes)
		}

		beforeCounters := make(map[uint32]netif.ByteCounters, len(selected))
		specs := make([]engine.InterfaceSpec, 0, len(selected))
		for _, ifc := range selected {
			if c, err := netif.ReadInterfaceBytes(ifc.IfIndex); err == nil {
				beforeCounters[ifc.IfIndex] = c
			}
			specs = append(specs, engine.InterfaceSpec{Interface: ifc})
		}

		combRes, err := engine.Download(sigCtx, engine.Config{
			URL:              rawURL,
			OutputPath:       filepath.Join(benchDir, "combined.bin"),
			Interfaces:       specs,
			MaxConnsPerIface: maxConns,
			MaxBytes:         targetBytes,
			ComputeSHA256:    true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "combined multi-NIC benchmark failed: %v\n", err)
			return 1
		}
		peakHeap = maxUint64(peakHeap, combRes.PeakHeapAllocBytes)

		eff := 0.0
		if sumSolo > 0 {
			eff = (combRes.AverageBps / sumSolo) * 100.0
		}

		var ifaceRows []ifaceBenchResult
		for _, ifc := range selected {
			id := ifc.StableID()
			var rxD, txD uint64
			verified := false
			if b, ok := beforeCounters[ifc.IfIndex]; ok {
				if a, err := netif.ReadInterfaceBytes(ifc.IfIndex); err == nil {
					d := netif.CounterDelta(b, a)
					rxD, txD = d.RxBytes, d.TxBytes
					verified = d.RxBytes > 0 && d.TxBytes > 0
				}
			}
			ifaceRows = append(ifaceRows, ifaceBenchResult{
				Name:            ifc.FriendlyName,
				Kind:            string(ifc.Kind),
				IfIndex:         ifc.IfIndex,
				PublicIP:        publicIPByID[id],
				SoloBps:         soloBps[id],
				CombinedBytes:   combRes.PerInterfaceBytes[id],
				OSRxBytesDelta:  rxD,
				OSTxBytesDelta:  txD,
				CounterVerified: verified,
			})
		}

		report.Mode = "multi-interface-aggregation"
		report.TargetBytes = combRes.TotalSize
		report.SingleStreamFallback = combRes.SingleStreamFallback
		report.SumSoloBps = sumSolo
		report.CombinedBps = combRes.AverageBps
		report.AggregationEfficiencyPct = eff
		report.PeakHeapMiB = float64(peakHeap) / (1024 * 1024)
		report.SHA256 = combRes.SHA256
		report.SHA256Verified = combRes.SHA256 != "" && combRes.SHA256 == expectedSHA
		report.Interfaces = ifaceRows
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}

	renderBenchScorecard(stdout, report)
	return 0
}

func renderBenchScorecard(w io.Writer, r benchReport) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, "=== Nexora Benchmark Scorecard ===")
	fmt.Fprintf(w, "  Mode             : %s\n", r.Mode)
	fmt.Fprintf(w, "  Evaluated Size   : %s (%d bytes)\n", formatBytes(r.TargetBytes), r.TargetBytes)
	fmt.Fprintf(w, "  Peak Heap RAM    : %.2f MiB\n", r.PeakHeapMiB)
	fmt.Fprintf(w, "  SHA-256 Match    : %v (%s)\n", r.SHA256Verified, r.SHA256)

	if r.Mode == "multi-interface-aggregation" {
		fmt.Fprintf(w, "  Sum of Solos     : %s/s\n", formatBytes(int64(r.SumSoloBps)))
		fmt.Fprintf(w, "  Combined Speed   : %s/s\n", formatBytes(int64(r.CombinedBps)))
		fmt.Fprintf(w, "  Aggregation Eff. : %.1f%%\n", r.AggregationEfficiencyPct)
	} else {
		fmt.Fprintf(w, "  1-Conn Speed     : %s/s\n", formatBytes(int64(r.SingleConnBps)))
		fmt.Fprintf(w, "  Multi-Conn Speed : %s/s (%.2fx)\n", formatBytes(int64(r.MultiConnBps)), r.SpeedupRatio)
	}

	fmt.Fprintln(w, "\n  Per-Interface Breakdown:")
	for _, ifc := range r.Interfaces {
		badge := "unverified"
		if ifc.CounterVerified {
			badge = "VERIFIED GetIfEntry2Ex"
		}
		fmt.Fprintf(w, "    - %-16s (Kind: %-10s | IP: %-15s) Solo: %10s/s | Data: %10s | OS Delta: Rx +%s / Tx +%s [%s]\n",
			ifc.Name, ifc.Kind, fallbackDash(ifc.PublicIP),
			formatBytes(int64(ifc.SoloBps)), formatBytes(ifc.CombinedBytes),
			formatBytes(int64(ifc.OSRxBytesDelta)), formatBytes(int64(ifc.OSTxBytesDelta)), badge)
	}

	if len(r.Notes) > 0 {
		fmt.Fprintln(w, "\n  Notes:")
		for _, n := range r.Notes {
			fmt.Fprintf(w, "    * %s\n", n)
		}
	}
}

func maxUint64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}
