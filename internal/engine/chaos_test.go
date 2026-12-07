package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/storage"
	"github.com/nexora-dl/nexora/internal/testserver"
)

type headerInjectRoundTripper struct {
	clientID string
	base     http.RoundTripper
}

func (h *headerInjectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("X-Nexora-Client-ID", h.clientID)
	return h.base.RoundTrip(clone)
}

func chaosClientFactory(srv *testserver.Server) ClientFactory {
	return func(iface netif.Interface, _ time.Duration) (*http.Client, error) {
		base := srv.HTTP.Client()
		return &http.Client{
			Transport: &headerInjectRoundTripper{
				clientID: iface.FriendlyName,
				base:     base.Transport,
			},
		}, nil
	}
}

func chaosIface(guid, name string, ifIdx uint32, metered bool, capBytes int64) InterfaceSpec {
	return InterfaceSpec{
		Interface: netif.Interface{
			GUID:          guid,
			IfIndex:       ifIdx,
			FriendlyName:  name,
			Kind:          netif.KindEthernet,
			LocalIPv4:     net.IPv4(10, 0, 0, byte(ifIdx)),
			LikelyMetered: metered,
		},
		CapBytes: capBytes,
	}
}

func TestChaosCrashRecovery25Cycles(t *testing.T) {
	const totalSize = 32 * 1024 * 1024 // 32x 1 MiB blocks
	srv := testserver.New(testserver.ChaosConfig{
		Size:               totalSize,
		Filename:           "crash25.bin",
		DefaultThrottleBps: 12 * 1024 * 1024,
	})
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "crash25.bin")
	tempPath := storage.TempPathFor(outPath)
	dbPath := storage.JournalPathFor(outPath)
	dlID := storage.DownloadID(srv.FileURL(), outPath)

	ifaces := []InterfaceSpec{chaosIface("{CRASH-IF}", "CrashTestNIC", 10, false, 0)}

	const targetCycles = 25
	var verifiedTornDetections int
	for cycle := 0; cycle < targetCycles; cycle++ {
		ctx, cancel := context.WithCancel(context.Background())
		var canceled atomic.Bool

		_, err := Download(ctx, Config{
			URL:              srv.FileURL(),
			OutputPath:       outPath,
			Interfaces:       ifaces,
			MaxConnsPerIface: 1,
			CheckpointBytes:  1024 * 1024, // commit every 1 MiB block for deterministic resume checkpoints
			ClientFactory:    chaosClientFactory(srv),
			OnProgress: func(snap ProgressSnapshot) {
				if snap.SessionBytes >= 1024*1024 && canceled.CompareAndSwap(false, true) {
					cancel()
				}
			},
		})
		cancel()

		if err == nil {
			// Completed early on later cycle; verify final hash and break.
			break
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cycle %d: expected context.Canceled, got %v", cycle, err)
		}

		// Inject a simulated torn-write byte corruption into one committed block.
		j, jErr := storage.OpenJournal(dbPath)
		if jErr != nil {
			t.Fatalf("cycle %d: OpenJournal: %v", cycle, jErr)
		}
		blocks, bErr := j.LoadCompletedBlocks(dlID)
		_ = j.Close()
		if bErr != nil {
			t.Fatalf("cycle %d: LoadCompletedBlocks: %v", cycle, bErr)
		}
		if len(blocks) > 0 {
			victim := blocks[cycle%len(blocks)]
			pf, oErr := os.OpenFile(tempPath, os.O_RDWR, 0o644)
			if oErr != nil {
				t.Fatalf("cycle %d: open part for corruption: %v", cycle, oErr)
			}
			var one [1]byte
			corruptOff := victim.Offset + (victim.Length / 2)
			if _, rErr := pf.ReadAt(one[:], corruptOff); rErr == nil {
				one[0] ^= 0xA5
				_, _ = pf.WriteAt(one[:], corruptOff)
				_ = pf.Sync()
				verifiedTornDetections++
			}
			_ = pf.Close()
		}
	}

	if verifiedTornDetections == 0 {
		t.Fatalf("expected torn-write corruptions to be injected across crash cycles")
	}

	// Final resume must finish cleanly with exact SHA-256.
	res, err := Download(context.Background(), Config{
		URL:              srv.FileURL(),
		OutputPath:       outPath,
		Interfaces:       ifaces,
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    chaosClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("final resume failed: %v", err)
	}
	if res.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("final SHA-256 mismatch after %d crash cycles: got %s want %s", verifiedTornDetections, res.SHA256, srv.ExpectedSHA256())
	}
	t.Logf("25-cycle crash-recovery passed (torn blocks injected & healed: %d, SHA-256 verified)", verifiedTornDetections)
}

func TestChaosStalledTailAndUpperHalfStealing(t *testing.T) {
	const totalSize = 6 * 1024 * 1024 // 6x 1 MiB blocks; initial 2-worker spawn gives blocks to all 3 NICs
	srv := testserver.New(testserver.ChaosConfig{
		Size:     totalSize,
		Filename: "steal.bin",
		ThrottlePerIPBps: map[string]int64{
			"Fast-Unlimited": 8 * 1024 * 1024,
			"Slow-Metered":   512 * 1024,
			"Capped-WiFi":    4 * 1024 * 1024,
		},
		StallClientID:   "Slow-Metered",
		StallAfterBytes: 0, // any non-probe range on Slow-Metered stalls immediately
		StallDuration:   4 * time.Second,
	})
	defer srv.Close()

	ifaces := []InterfaceSpec{
		chaosIface("{FAST}", "Fast-Unlimited", 10, false, 0),
		chaosIface("{SLOW}", "Slow-Metered", 11, true, 0),
		chaosIface("{CAP}", "Capped-WiFi", 12, false, 2*1024*1024),
	}

	outPath := filepath.Join(t.TempDir(), "steal.bin")
	res, err := Download(context.Background(), Config{
		URL:              srv.FileURL(),
		OutputPath:       outPath,
		Interfaces:       ifaces,
		MaxConnsPerIface: 2,
		StallDuration:    250 * time.Millisecond,
		ComputeSHA256:    true,
		ClientFactory:    chaosClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if res.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("SHA-256 mismatch: got %s want %s", res.SHA256, srv.ExpectedSHA256())
	}
	if res.TotalSteals == 0 {
		t.Fatalf("expected TotalSteals > 0 when Slow-Metered stalled, got 0")
	}
	if got := res.PerInterfaceBytes["{CAP}"]; got > 2*1024*1024 {
		t.Fatalf("Capped-WiFi exceeded 2 MiB cap: %d", got)
	}
	t.Logf("Tail stealing verified: TotalSteals=%d, Fast=%d, Slow=%d, Cap=%d",
		res.TotalSteals, res.PerInterfaceBytes["{FAST}"], res.PerInterfaceBytes["{SLOW}"], res.PerInterfaceBytes["{CAP}"])
}

func TestChaosIPBoundSignedRedirects(t *testing.T) {
	const totalSize = 8 * 1024 * 1024
	srv := testserver.New(testserver.ChaosConfig{
		Size:                   totalSize,
		Filename:               "ipbound.bin",
		IPBoundSignedRedirects: true,
	})
	defer srv.Close()

	ifaces := []InterfaceSpec{
		chaosIface("{IF-A}", "Iface-A", 10, false, 0),
		chaosIface("{IF-B}", "Iface-B", 11, false, 0),
	}

	outPath := filepath.Join(t.TempDir(), "ipbound.bin")
	res, err := Download(context.Background(), Config{
		URL:              srv.FileURL(),
		OutputPath:       outPath,
		Interfaces:       ifaces,
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    chaosClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if res.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("SHA-256 mismatch: got %s want %s", res.SHA256, srv.ExpectedSHA256())
	}
	stats := srv.Stats()
	if stats.Status403Count == 0 {
		t.Fatalf("expected secondary interface to hit 403 on primary signed URL before self-resolving")
	}
	t.Logf("IP-bound redirect recovery verified (403s caught & re-resolved: %d, SHA-256 matched)", stats.Status403Count)
}

func TestChaosETagMutationAnd429AIMD(t *testing.T) {
	t.Run("429_AIMD_Recovery", func(t *testing.T) {
		const totalSize = 6 * 1024 * 1024
		srv := testserver.New(testserver.ChaosConfig{
			Size:              totalSize,
			Filename:          "ratelimit.bin",
			Inject429EveryN:   2,
			Max429Count:       2,
			RetryAfterSeconds: 1,
		})
		defer srv.Close()

		outPath := filepath.Join(t.TempDir(), "ratelimit.bin")
		res, err := Download(context.Background(), Config{
			URL:              srv.FileURL(),
			OutputPath:       outPath,
			Interfaces:       []InterfaceSpec{chaosIface("{IF-429}", "Iface-429", 10, false, 0)},
			MaxConnsPerIface: 3,
			ComputeSHA256:    true,
			ClientFactory:    chaosClientFactory(srv),
		})
		if err != nil {
			t.Fatalf("Download failed under 429 injection: %v", err)
		}
		if res.SHA256 != srv.ExpectedSHA256() {
			t.Fatalf("SHA-256 mismatch: got %s want %s", res.SHA256, srv.ExpectedSHA256())
		}
		if srv.Stats().Status429Count == 0 {
			t.Fatalf("expected 429 responses to be injected")
		}
	})

	t.Run("ETag_Mutation_Abort", func(t *testing.T) {
		const totalSize = 8 * 1024 * 1024
		srv := testserver.New(testserver.ChaosConfig{
			Size:                 totalSize,
			Filename:             "etagchg.bin",
			MutateETagAfterBytes: 1024 * 1024,
		})
		defer srv.Close()

		outPath := filepath.Join(t.TempDir(), "etagchg.bin")
		_, err := Download(context.Background(), Config{
			URL:              srv.FileURL(),
			OutputPath:       outPath,
			Interfaces:       []InterfaceSpec{chaosIface("{IF-ETAG}", "Iface-ETag", 10, false, 0)},
			MaxConnsPerIface: 1,
			ClientFactory:    chaosClientFactory(srv),
		})
		if !errors.Is(err, ErrEntityMismatch) {
			t.Fatalf("expected ErrEntityMismatch on mid-transfer ETag change, got %v", err)
		}
		if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
			t.Fatalf("corrupted/mismatched final file must not be created on ETag mismatch")
		}
	})
}

func TestChaosMemoryBound256MiBSlidingWindow(t *testing.T) {
	const totalSize = 264 * 1024 * 1024 // > 256 MiB sliding window (4 MiB blocks)
	srv := testserver.New(testserver.ChaosConfig{
		Size:     totalSize,
		Filename: "large264mb.bin",
	})
	defer srv.Close()

	// Sample heap continuously during the 264 MiB download.
	runtime.GC()
	var peakHeapAlloc uint64
	var peakHeapInuse uint64
	stopSample := make(chan struct{})
	sampleDone := make(chan struct{})
	go func() {
		defer close(sampleDone)
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopSample:
				return
			case <-ticker.C:
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				if ms.HeapAlloc > peakHeapAlloc {
					peakHeapAlloc = ms.HeapAlloc
				}
				if ms.HeapInuse > peakHeapInuse {
					peakHeapInuse = ms.HeapInuse
				}
			}
		}
	}()

	outPath := filepath.Join(t.TempDir(), "large264mb.bin")
	res, err := Download(context.Background(), Config{
		URL:        srv.FileURL(),
		OutputPath: outPath,
		Interfaces: []InterfaceSpec{
			chaosIface("{MEM-1}", "MemNIC-1", 10, false, 0),
			chaosIface("{MEM-2}", "MemNIC-2", 11, false, 0),
		},
		MaxConnsPerIface: 4,
		ComputeSHA256:    true,
		ClientFactory:    chaosClientFactory(srv),
	})
	close(stopSample)
	<-sampleDone

	if err != nil {
		t.Fatalf("264 MiB download failed: %v", err)
	}
	if res.PeakHeapAllocBytes > peakHeapAlloc {
		peakHeapAlloc = res.PeakHeapAllocBytes
	}
	if res.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("264 MiB SHA-256 mismatch: got %s want %s", res.SHA256, srv.ExpectedSHA256())
	}

	const maxAllowedHeap = 100 * 1024 * 1024
	if peakHeapAlloc >= maxAllowedHeap {
		t.Fatalf("peak HeapAlloc %.2f MiB exceeded 100 MiB budget", float64(peakHeapAlloc)/(1024*1024))
	}
	t.Logf("264 MiB sliding-window download verified: Peak HeapAlloc=%.2f MiB, Peak HeapInuse=%.2f MiB, Elapsed=%s, Avg=%.2f MiB/s",
		float64(peakHeapAlloc)/(1024*1024),
		float64(peakHeapInuse)/(1024*1024),
		res.Elapsed.Round(time.Millisecond),
		res.AverageBps/(1024*1024),
	)
}

func TestChaosDiskFullWriteErrorPreservesWAL(t *testing.T) {
	const totalSize = 8 * 1024 * 1024 // 8x 1 MiB blocks
	srv := testserver.New(testserver.ChaosConfig{
		Size:     totalSize,
		Filename: "diskfull.bin",
	})
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "diskfull.bin")
	tempPath := storage.TempPathFor(outPath)
	dbPath := storage.JournalPathFor(outPath)
	dlID := storage.DownloadID(srv.FileURL(), outPath)
	ifaces := []InterfaceSpec{chaosIface("{DISK-IF}", "DiskNIC", 10, false, 0)}

	// Fail writes once offset >= 4 MiB (simulating ENOSPC).
	_, err := Download(context.Background(), Config{
		URL:              srv.FileURL(),
		OutputPath:       outPath,
		Interfaces:       ifaces,
		MaxConnsPerIface: 1,
		CheckpointBytes:  1024 * 1024,
		WriteHook: func(offset int64, _ []byte) error {
			if offset >= 4*1024*1024 {
				return fmt.Errorf("simulated ENOSPC: no space left on device")
			}
			return nil
		},
		ClientFactory: chaosClientFactory(srv),
	})
	if err == nil {
		t.Fatalf("expected write error on simulated ENOSPC")
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatalf("final file must not exist after write failure")
	}

	// Verify previously committed WAL blocks are 100% intact (0 corrupted).
	j, err := storage.OpenJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	pf, err := os.OpenFile(tempPath, os.O_RDWR, 0o644)
	if err != nil {
		_ = j.Close()
		t.Fatalf("open part: %v", err)
	}
	valid, corrupted, verErr := j.VerifyBlocks(dlID, pf)
	_ = pf.Close()
	_ = j.Close()
	if verErr != nil {
		t.Fatalf("VerifyBlocks: %v", verErr)
	}
	if len(corrupted) != 0 {
		t.Fatalf("expected 0 corrupted blocks on ENOSPC abort, got %d", len(corrupted))
	}
	if len(valid) == 0 {
		t.Fatalf("expected >= 1 committed valid blocks before ENOSPC")
	}

	// Resume cleanly once space is freed.
	res, err := Download(context.Background(), Config{
		URL:              srv.FileURL(),
		OutputPath:       outPath,
		Interfaces:       ifaces,
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    chaosClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("resume after ENOSPC failed: %v", err)
	}
	if res.ResumedBytes <= 0 {
		t.Fatalf("expected ResumedBytes > 0 after ENOSPC checkpoint")
	}
	if res.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("SHA-256 mismatch after ENOSPC resume: got %s want %s", res.SHA256, srv.ExpectedSHA256())
	}
}
