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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/daemon"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/torrent"
)

func runTorrent(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: nexora torrent <add|probe> <magnet-or-file> [flags]")
		return 2
	}
	switch args[0] {
	case "probe":
		return runTorrentProbe(args[1:], stdout, stderr)
	case "add":
		return runTorrentAdd(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown torrent subcommand %q\n", args[0])
		return 2
	}
}

func runTorrentProbe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("torrent probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(reorderArgs(args, map[string]bool{"json": true, "h": true, "help": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "error: missing magnet URI or .torrent path")
		return 2
	}
	src := fs.Arg(0)

	tmpDir, _ := os.MkdirTemp("", "nexora-tor-probe-*")
	defer os.RemoveAll(tmpDir)
	st, err := torrent.OpenStore(filepath.Join(tmpDir, "torrents.db"))
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer st.Close()
	mgr, err := torrent.NewManager(torrent.ManagerOptions{Store: st, DefaultSaveDir: tmpDir})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer mgr.Close()

	info, err := mgr.Probe(src, nil)
	if err != nil {
		fmt.Fprintf(stderr, "torrent probe error: %v\n", err)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
		return 0
	}
	fmt.Fprintf(stdout, "Name:      %s\nInfoHash:  %s\nTotalSize: %s\n", info.Name, info.InfoHash, formatBytes(info.TotalBytes))
	for _, f := range info.Files {
		fmt.Fprintf(stdout, "  [%d] %s (%s)\n", f.Index, f.Path, formatBytes(f.Length))
	}
	return 0
}

func runTorrentAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("torrent add", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		ifaceFlag  string
		saveDir    string
		filesFlag  string
		ratioLimit float64
		autoStop   bool
	)
	fs.StringVar(&ifaceFlag, "interface", "", "unlimited interface name or GUID to bind (with Kill-Switch)")
	fs.StringVar(&saveDir, "save-dir", "", "destination directory")
	fs.StringVar(&filesFlag, "files", "", "comma-separated file indices to download (empty = all)")
	fs.Float64Var(&ratioLimit, "seed-ratio", 0, "optional seed ratio limit")
	fs.BoolVar(&autoStop, "stop-on-complete", false, "stop seeding once download completes")

	if err := fs.Parse(reorderArgs(args, map[string]bool{"stop-on-complete": true, "h": true, "help": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "error: missing magnet URI or .torrent path")
		return 2
	}
	src := fs.Arg(0)

	var selected []int
	if strings.TrimSpace(filesFlag) != "" {
		for _, part := range strings.Split(filesFlag, ",") {
			if idx, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
				selected = append(selected, idx)
			}
		}
	}

	dataDir := daemon.DefaultDataDir()
	st, err := torrent.OpenStore(filepath.Join(dataDir, "torrents.db"))
	if err != nil {
		fmt.Fprintf(stderr, "error opening torrent store: %v\n", err)
		return 1
	}
	defer st.Close()

	mon := netif.NewMonitor(netif.MonitorOptions{PollInterval: 2 * time.Second})
	if err := mon.Start(context.Background()); err != nil {
		mon = nil
	} else {
		defer mon.Close()
	}

	mgr, err := torrent.NewManager(torrent.ManagerOptions{
		Store:            st,
		DefaultSaveDir:   saveDir,
		Monitor:          mon,
		PreferredIfaceID: ifaceFlag,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error starting torrent engine: %v\n", err)
		return 1
	}
	defer mgr.Close()

	snap, err := mgr.Add(torrent.AddRequest{
		MagnetOrPath:    src,
		SaveDir:         saveDir,
		SelectedFiles:   selected,
		InterfaceID:     ifaceFlag,
		SeedRatioLimit:  ratioLimit,
		AutoStopSeeding: autoStop,
	})
	if err != nil {
		fmt.Fprintf(stderr, "torrent add error: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Added Torrent %q (%s)\nBound Unlimited Interface: %s [Kill-Switch Armed=%v]\nSaveDir: %s\n",
		snap.Name, snap.InfoHash, snap.BoundIfaceName, snap.KillSwitchArmed, snap.SaveDir)

	sigCtx, sigCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-sigCtx.Done():
			return 0
		case <-ticker.C:
			for _, cur := range mgr.List() {
				if cur.ID != snap.ID {
					continue
				}
				fmt.Fprintf(stdout, "\r[%s] %s / %s (↓ %s/s | Peers:%d | Seeders:%d | KS:%v)   ",
					cur.Status, formatBytes(cur.DownloadedBytes), formatBytes(cur.TotalBytes),
					formatBytes(int64(cur.DownloadBps)), cur.PeersConnected, cur.Seeders, cur.KillSwitchArmed)
				if cur.Status == torrent.StatusCompleted || cur.Status == torrent.StatusPausedKillSwitch {
					fmt.Fprintln(stdout)
					if cur.Status == torrent.StatusPausedKillSwitch {
						fmt.Fprintf(stderr, "Kill-Switch tripped: %s\n", cur.KillSwitchReason)
						return 1
					}
					return 0
				}
			}
		}
	}
}
