package torrent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	bt "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	btstorage "github.com/anacrolix/torrent/storage"

	"github.com/nexora-dl/nexora/internal/netif"
)

func buildTestTorrent(t *testing.T) (seedDir string, torrentBytes []byte, keepSHA string) {
	t.Helper()
	seedDir = t.TempDir()
	bundleDir := filepath.Join(seedDir, "bundle")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}

	keepData := bytes.Repeat([]byte{0x42}, 128*1024)
	skipData := bytes.Repeat([]byte{0x99}, 64*1024)
	if err := os.WriteFile(filepath.Join(bundleDir, "keep.bin"), keepData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "skip.bin"), skipData, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(keepData)
	keepSHA = hex.EncodeToString(sum[:])

	info := metainfo.Info{
		Name:        "bundle",
		PieceLength: 16 * 1024,
	}
	if err := info.BuildFromFilePath(bundleDir); err != nil {
		t.Fatalf("BuildFromFilePath: %v", err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("marshal info: %v", err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	mi.SetDefaults()

	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatalf("mi.Write: %v", err)
	}
	return seedDir, buf.Bytes(), keepSHA
}

func TestTorrentEngineLocalSeedingAndSelectiveDownload(t *testing.T) {
	seedDir, torrentBytes, keepSHA := buildTestTorrent(t)

	// Start local loopback seeder client.
	seederStorage := btstorage.NewFileOpts(btstorage.NewFileClientOpts{
		ClientBaseDir:   seedDir,
		PieceCompletion: btstorage.NewMapPieceCompletion(),
		DisableMmap:     true,
	})
	defer seederStorage.Close()

	seedCfg := bt.NewDefaultClientConfig()
	seedCfg.DataDir = seedDir
	seedCfg.DefaultStorage = seederStorage
	seedCfg.Seed = true
	seedCfg.NoDHT = true
	seedCfg.DisableTrackers = true
	seedCfg.DisableUTP = true
	seedCfg.DisableIPv6 = true
	seedCfg.NoDefaultPortForwarding = true
	seedCfg.DisableWebtorrent = true
	seedCfg.ListenHost = func(string) string { return "127.0.0.1" }
	seedCfg.ListenPort = 0

	seederCl, err := bt.NewClient(seedCfg)
	if err != nil {
		t.Fatalf("seeder NewClient: %v", err)
	}
	defer seederCl.Close()

	mi, err := metainfo.Load(bytes.NewReader(torrentBytes))
	if err != nil {
		t.Fatalf("metainfo.Load: %v", err)
	}
	seedTor, err := seederCl.AddTorrent(mi)
	if err != nil {
		t.Fatalf("seeder AddTorrent: %v", err)
	}
	<-seedTor.GotInfo()
	seedTor.VerifyData()

	seederAddr := fmt.Sprintf("127.0.0.1:%d", seederCl.LocalPort())

	// Create Nexora Torrent Manager with loopback-compatible dialer pinned to an unlimited NIC.
	workDir := t.TempDir()
	store, err := OpenStore(filepath.Join(workDir, "torrents.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	base := filepath.Join(workDir, "Nexora")
	saveDir := filepath.Join(base, "Torrents")
	unlimitedIface := netif.Interface{
		GUID:         "{ETH-TOR}",
		IfIndex:      21,
		FriendlyName: "Ethernet",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := NewManager(ManagerOptions{
		Store:          store,
		DefaultSaveDir: saveDir,
		ManagedBase:    func() string { return base },
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{unlimitedIface}, nil
		},
		DialOverride: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
		ClientConfigHook: func(cfg *bt.ClientConfig) {
			cfg.NoDHT = true
			cfg.DisableTrackers = true
			cfg.DisableUTP = true
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(base, old, old); err != nil {
		t.Fatal(err)
	}
	// Find index of keep.bin.
	probe, err := mgr.Probe("", torrentBytes)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	keepIdx := -1
	for _, f := range probe.Files {
		if filepath.Base(f.Path) == "keep.bin" {
			keepIdx = f.Index
		}
	}
	if keepIdx < 0 {
		t.Fatalf("keep.bin not found in probe files: %+v", probe.Files)
	}

	snap, err := mgr.Add(AddRequest{
		TorrentBase64:   base64.StdEncoding.EncodeToString(torrentBytes),
		SelectedFiles:   []int{keepIdx},
		AutoStopSeeding: true,
		PeerAddrs:       []string{seederAddr},
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !snap.KillSwitchArmed || snap.KillSwitchTripped {
		t.Fatalf("expected armed non-tripped kill-switch, got %+v", snap)
	}

	deadline := time.Now().Add(15 * time.Second)
	var finished Snapshot
	for time.Now().Before(deadline) {
		for _, s := range mgr.List() {
			if s.ID == snap.ID && s.Status == StatusCompleted {
				finished = s
				break
			}
		}
		if finished.Status == StatusCompleted {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if finished.Status != StatusCompleted {
		t.Fatalf("torrent did not complete selective download: %+v", mgr.List())
	}

	for stop := time.Now().Add(3 * time.Second); ; {
		st, err := os.Stat(base)
		if err == nil && st.ModTime().After(old.Add(time.Hour)) {
			break
		}
		if time.Now().After(stop) {
			t.Fatal("torrent completion did not refresh managed root")
		}
		time.Sleep(20 * time.Millisecond)
	}
	gotBytes, err := os.ReadFile(filepath.Join(saveDir, "bundle", "keep.bin"))
	if err != nil {
		t.Fatalf("read downloaded keep.bin: %v", err)
	}
	gotSum := sha256.Sum256(gotBytes)
	if hex.EncodeToString(gotSum[:]) != keepSHA {
		t.Fatalf("keep.bin SHA-256 mismatch: got %x want %s", gotSum, keepSHA)
	}

	// Verify StopSeeding transitions cleanly.
	if _, err := mgr.StopSeeding(snap.ID); err != nil {
		t.Fatalf("StopSeeding: %v", err)
	}
}

func TestTorrentKillSwitchRejectsMeteredAndHaltsOnInterfaceDrop(t *testing.T) {
	_, torrentBytes, _ := buildTestTorrent(t)
	b64 := base64.StdEncoding.EncodeToString(torrentBytes)

	// 1. Metered-only environment MUST fail with ErrMeteredInterfaceBlocked.
	dir1 := t.TempDir()
	st1, err := OpenStore(filepath.Join(dir1, "torrents.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()

	mgrMetered, err := NewManager(ManagerOptions{
		Store:          st1,
		DefaultSaveDir: filepath.Join(dir1, "dl"),
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{{
				GUID:          "{USB-TETHER}",
				IfIndex:       33,
				FriendlyName:  "iPhone USB",
				Kind:          netif.KindUSBTether,
				LikelyMetered: true,
				LocalIPv4:     net.IPv4(172, 20, 10, 2),
			}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgrMetered.Close()

	if _, err := mgrMetered.Add(AddRequest{TorrentBase64: b64}); !errors.Is(err, ErrMeteredInterfaceBlocked) {
		t.Fatalf("expected ErrMeteredInterfaceBlocked for metered adapter, got %v", err)
	}

	// 2. Unlimited adapter: verify Kill-Switch blocks all dials after interface drop.
	dir2 := t.TempDir()
	st2, err := OpenStore(filepath.Join(dir2, "torrents.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	var dialAttempts atomic.Int32
	ethIface := netif.Interface{
		GUID:         "{ETH-PRIMARY}",
		IfIndex:      10,
		FriendlyName: "Ethernet",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := NewManager(ManagerOptions{
		Store:          st2,
		DefaultSaveDir: filepath.Join(dir2, "dl"),
		DiscoverFunc:   func() ([]netif.Interface, error) { return []netif.Interface{ethIface}, nil },
		DialOverride: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialAttempts.Add(1)
			return nil, context.DeadlineExceeded
		},
		ClientConfigHook: func(cfg *bt.ClientConfig) {
			cfg.NoDHT = true
			cfg.DisableTrackers = true
			cfg.DisableUTP = true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	snap, err := mgr.Add(AddRequest{TorrentBase64: b64})
	if err != nil {
		t.Fatalf("Add on unlimited iface: %v", err)
	}

	// Simulate OS interface disconnect.
	mgr.HandleInterfaceEvent(netif.InterfaceEvent{
		Type:      netif.EventRemoved,
		Interface: ethIface,
	})

	list := mgr.List()
	if len(list) != 1 || list[0].Status != StatusPausedKillSwitch || !list[0].KillSwitchTripped {
		t.Fatalf("expected StatusPausedKillSwitch & KillSwitchTripped=true, got %+v", list)
	}

	before := dialAttempts.Load()
	_, dialErr := mgr.KillSwitchDialer()(context.Background(), "tcp4", "198.51.100.10:6881")
	if !errors.Is(dialErr, ErrKillSwitchTripped) {
		t.Fatalf("expected ErrKillSwitchTripped from KillSwitchDialer, got %v", dialErr)
	}
	if dialAttempts.Load() != before {
		t.Fatalf("expected 0 dial calls after kill-switch trip (got %d new calls)", dialAttempts.Load()-before)
	}
	_ = snap
}
