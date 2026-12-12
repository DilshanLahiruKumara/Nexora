package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/daemon"
	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/queue"
	"github.com/nexora-dl/nexora/internal/torrent"
	"github.com/nexora-dl/nexora/internal/updater"
)

func runDaemon(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		port     int
		noTray   bool
		dataDir  string
		pipeName string
		openUI   bool
	)

	fs.IntVar(&port, "port", 0, "localhost TCP port (0 = ephemeral free port)")
	fs.BoolVar(&noTray, "no-tray", false, "disable Windows system tray icon")
	fs.StringVar(&dataDir, "data-dir", daemon.DefaultDataDir(), "state directory for SQLite queue and daemon.json")
	fs.StringVar(&pipeName, "pipe", ipc.DefaultPipeName(), "Windows Named Pipe path for browser native messaging")
	fs.BoolVar(&openUI, "open-ui", false, "launch Desktop UI window on startup")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	releaseLock, alreadyRunning, lockErr := acquireDaemonSingleInstance()
	if alreadyRunning {
		fmt.Fprintln(stdout, "Nexora daemon is already running.")
		return 0
	}
	if lockErr != nil {
		fmt.Fprintf(stderr, "warning: could not acquire single-instance mutex: %v\n", lockErr)
	} else if releaseLock != nil {
		defer releaseLock()
	}
	if err := media.CleanupStaleCookies(); err != nil {
		fmt.Fprintf(stderr, "warning: cookie cleanup: %v\n", err)
	}

	store, err := queue.OpenStore(filepath.Join(dataDir, "nexora.db"))
	if err != nil {
		fmt.Fprintf(stderr, "error opening queue store: %v\n", err)
		return 1
	}
	defer store.Close()

	sigCtx, sigCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	mon := netif.NewMonitor(netif.MonitorOptions{
		PollInterval: 2 * time.Second,
		ProbeFunc: func(ctx context.Context, ifc netif.Interface) error {
			res := dialer.ProbeInterface(ctx, ifc, 3*time.Second)
			if res.Error != "" {
				return errors.New(res.Error)
			}
			return nil
		},
	})
	if err := mon.Start(sigCtx); err != nil {
		fmt.Fprintf(stderr, "warning: interface monitor disabled (%v)\n", err)
		mon = nil
	} else {
		defer mon.Close()
	}

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:        store,
		Monitor:      mon,
		OnExitDaemon: sigCancel,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error starting queue manager: %v\n", err)
		return 1
	}
	defer mgr.Close()

	var torMgr *torrent.Manager
	if torStore, tErr := torrent.OpenStore(filepath.Join(dataDir, "torrents.db")); tErr == nil {
		defer torStore.Close()
		if tm, tmErr := torrent.NewManager(torrent.ManagerOptions{
			Store:          torStore,
			DefaultSaveDir: filepath.Join(mgr.GetSettings().DownloadDir, queue.CategoryTorrents),
			Monitor:        mon,
		}); tmErr == nil {
			torMgr = tm
			defer torMgr.Close()
		}
	}

	upd := updater.NewManager(updater.Config{
		CurrentVersion: version,
		ClientFactory:  mgr.RoutedHTTPClient,
		PauseAll:       mgr.PauseAll,
		Shutdown:       sigCancel,
	})
	upd.StartAutoCheckLoop(sigCtx, func() bool {
		return mgr.GetSettings().AutoCheckUpdates
	}, 15*time.Second, 12*time.Hour)

	var srv *daemon.Server
	srv, err = daemon.NewServer(daemon.Config{
		Port:     port,
		PipeName: pipeName,
		DataDir:  dataDir,
		Version:  version,
		Manager:  mgr,
		Torrents: torMgr,
		Updater:  upd,
		OnOpenUI: func() {
			if srv != nil {
				_ = daemon.LaunchAppWindow(srv.UIURL())
			}
		},
		OnQuit: sigCancel,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error starting daemon server: %v\n", err)
		return 1
	}
	srv.Start()
	defer srv.Close()

	var tray *daemon.TrayController
	if !noTray {
		tray = daemon.StartTray(daemon.TrayCallbacks{
			OnOpenUI:       func() { _ = daemon.LaunchAppWindow(srv.UIURL()) },
			OnPauseAll:     func() { mgr.PauseAll() },
			OnTogglePolite: func() { _, _ = mgr.TogglePoliteMode() },
			OnCheckUpdates: func() {
				go func() {
					_, _ = upd.CheckForUpdate(sigCtx)
				}()
				if srv != nil {
					_ = daemon.LaunchAppWindow(srv.UIURL())
				}
			},
			OnQuit: func() { sigCancel() },
		})
		defer tray.Close()
	}

	fmt.Fprintf(stdout, "Nexora Daemon (%s) running at %s\n", version, srv.BaseURL())
	fmt.Fprintf(stdout, "Session info written to %s\n", daemon.InfoPath(dataDir))

	if openUI {
		_ = daemon.LaunchAppWindow(srv.UIURL())
	}

	<-sigCtx.Done()
	fmt.Fprintln(stdout, "Shutting down Nexora daemon cleanly...")
	if tray != nil {
		tray.RemoveIconOnly()
	}
	// Hard 3s failsafe guarantees clean termination even if an OS handle stalls.
	failsafe := time.AfterFunc(3*time.Second, func() {
		if tray != nil {
			tray.RemoveIconOnly()
		}
		os.Exit(0)
	})
	defer failsafe.Stop()
	return 0
}

func runUI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		port    int
		dataDir string
	)
	fs.IntVar(&port, "port", 0, "preferred daemon localhost port when starting a new daemon")
	fs.StringVar(&dataDir, "data-dir", daemon.DefaultDataDir(), "daemon data directory")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if info, ok := checkRunningDaemon(dataDir); ok {
		url := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", info.Port, info.Token)
		if err := daemon.LaunchAppWindow(url); err != nil {
			fmt.Fprintf(stderr, "error launching UI window: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Opened Nexora UI connected to running daemon on 127.0.0.1:%d\n", info.Port)
		return 0
	}

	daemonArgs := []string{"daemon", fmt.Sprintf("--port=%d", port), "--data-dir=" + dataDir}
	if err := daemon.LaunchDetachedDaemon("", daemonArgs...); err != nil {
		fmt.Fprintf(stderr, "error starting background daemon: %v\n", err)
		return 1
	}

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := checkRunningDaemon(dataDir); ok {
			url := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", info.Port, info.Token)
			if err := daemon.LaunchAppWindow(url); err != nil {
				fmt.Fprintf(stderr, "error launching UI window: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Started Nexora daemon (127.0.0.1:%d) and launched Desktop UI.\n", info.Port)
			return 0
		}
		time.Sleep(150 * time.Millisecond)
	}

	fmt.Fprintln(stderr, "error: timed out waiting for background Nexora daemon to become ready")
	return 1
}

func checkRunningDaemon(dataDir string) (*daemon.DaemonInfo, bool) {
	info, err := daemon.ReadDaemonInfo(dataDir)
	if err != nil {
		return nil, false
	}
	client := &http.Client{Timeout: 800 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", info.Port), nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	return info, true
}
