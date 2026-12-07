package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	"github.com/nexora-dl/nexora/internal/storage"
)

func makePayloadAndHash(size int) ([]byte, string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:]), nil
}

func testClientFactory(srv *httptest.Server) ClientFactory {
	return func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
		return srv.Client(), nil
	}
}

func testInterfaces() []InterfaceSpec {
	return []InterfaceSpec{
		{
			Interface: netif.Interface{
				GUID:         "{IF-ETH}",
				IfIndex:      10,
				FriendlyName: "Ethernet",
				Kind:         netif.KindEthernet,
				LocalIPv4:    net.IPv4(192, 168, 1, 10),
			},
		},
		{
			Interface: netif.Interface{
				GUID:          "{IF-WIFI}",
				IfIndex:       12,
				FriendlyName:  "Wi-Fi",
				Kind:          netif.KindWiFi,
				LocalIPv4:     net.IPv4(172, 20, 10, 4),
				LikelyMetered: false,
			},
		},
	}
}

func newRangeTestServer(payload []byte, etag string, delayPerChunk time.Duration, onRangeServed func()) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Disposition", `attachment; filename="payload.bin"`)

		rangeHdr := r.Header.Get("Range")
		if rangeHdr == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(payload)
			}
			return
		}

		// Parse "bytes=start-end".
		spec := strings.TrimPrefix(rangeHdr, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		start, _ := strconv.Atoi(parts[0])
		end := len(payload) - 1
		if len(parts) == 2 && parts[1] != "" {
			if e, err := strconv.Atoi(parts[1]); err == nil && e < end {
				end = e
			}
		}
		if start < 0 || start >= len(payload) || end < start {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}

		if delayPerChunk > 0 && end > start {
			time.Sleep(delayPerChunk)
		}

		slice := payload[start : end+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		w.WriteHeader(http.StatusPartialContent)
		if r.Method != http.MethodHead {
			if onRangeServed != nil && end > start {
				onRangeServed()
			}
			_, _ = w.Write(slice)
		}
	}))
}

func TestMultiWorkerRangedDownloadSHA256(t *testing.T) {
	const size = 6 * 1024 * 1024 // 6 MiB -> 6x 1 MiB blocks
	payload, wantSHA, err := makePayloadAndHash(size)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}

	srv := newRangeTestServer(payload, `"test-etag-1"`, 0, nil)
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "multi.bin")
	res, err := Download(context.Background(), Config{
		URL:              srv.URL + "/multi.bin",
		OutputPath:       outPath,
		Interfaces:       testInterfaces(),
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if res.SingleStreamFallback {
		t.Fatalf("expected multi-worker ranged download, got SingleStreamFallback=true")
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("SHA-256 mismatch: got %s, want %s", res.SHA256, wantSHA)
	}
	if res.TotalSize != size {
		t.Fatalf("TotalSize=%d, want %d", res.TotalSize, size)
	}
}

func TestServerIgnoringRangeFallback(t *testing.T) {
	const size = 2 * 1024 * 1024
	payload, wantSHA, err := makePayloadAndHash(size)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}

	// Server ignores Range header and always replies 200 OK.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "fallback.bin")
	res, err := Download(context.Background(), Config{
		URL:           srv.URL + "/fallback.bin",
		OutputPath:    outPath,
		Interfaces:    testInterfaces(),
		ComputeSHA256: true,
		ClientFactory: testClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if !res.SingleStreamFallback {
		t.Fatalf("expected SingleStreamFallback=true when server returns 200 OK")
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("SHA-256 mismatch: got %s, want %s", res.SHA256, wantSHA)
	}
}

func TestMidDownloadCancelAndResume(t *testing.T) {
	const size = 8 * 1024 * 1024 // 8x 1 MiB blocks
	payload, wantSHA, err := makePayloadAndHash(size)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var servedChunks atomic.Int32
	var fastMode atomic.Bool
	srv := newRangeTestServer(payload, `"resume-etag"`, 80*time.Millisecond, func() {
		if !fastMode.Load() && servedChunks.Add(1) == 2 {
			cancel()
		}
	})
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "resume.bin")
	_, err = Download(ctx, Config{
		URL:              srv.URL + "/resume.bin",
		OutputPath:       outPath,
		Interfaces:       testInterfaces()[:1],
		MaxConnsPerIface: 1,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on mid-download cancel, got %v", err)
	}

	// Verify .nexora.part and .nexora.db exist before resume.
	if _, statErr := os.Stat(storage.TempPathFor(outPath)); statErr != nil {
		t.Fatalf("expected .nexora.part to exist after cancel: %v", statErr)
	}
	if _, statErr := os.Stat(storage.JournalPathFor(outPath)); statErr != nil {
		t.Fatalf("expected .nexora.db to exist after cancel: %v", statErr)
	}

	// Resume on the same URL (now without throttling/canceling).
	fastMode.Store(true)
	res, err := Download(context.Background(), Config{
		URL:              srv.URL + "/resume.bin",
		OutputPath:       outPath,
		Interfaces:       testInterfaces(),
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("Resume Download failed: %v", err)
	}
	if res.ResumedBytes <= 0 {
		t.Fatalf("expected ResumedBytes > 0 on resume, got %d", res.ResumedBytes)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("Resumed SHA-256 mismatch: got %s, want %s", res.SHA256, wantSHA)
	}
}

func TestPerInterfaceDataCapEnforcement(t *testing.T) {
	const size = 6 * 1024 * 1024 // 6x 1 MiB blocks
	payload, wantSHA, err := makePayloadAndHash(size)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}

	srv := newRangeTestServer(payload, `"cap-etag"`, 0, nil)
	defer srv.Close()

	ifaces := testInterfaces()
	const capLimit = 2 * 1024 * 1024
	ifaces[1].CapBytes = capLimit
	ifaces[1].Interface.LikelyMetered = true

	outPath := filepath.Join(t.TempDir(), "capped.bin")
	res, err := Download(context.Background(), Config{
		URL:              srv.URL + "/capped.bin",
		OutputPath:       outPath,
		Interfaces:       ifaces,
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("SHA-256 mismatch: got %s, want %s", res.SHA256, wantSHA)
	}
	wifiBytes := res.PerInterfaceBytes["{IF-WIFI}"]
	if wifiBytes > capLimit {
		t.Fatalf("capped interface exceeded cap: downloaded %d > cap %d", wifiBytes, capLimit)
	}

	// Ensure sidecar .nexora.db was removed cleanly on completion.
	if _, err := os.Stat(storage.JournalPathFor(outPath)); !os.IsNotExist(err) {
		t.Fatalf("expected sidecar journal to be deleted after completion")
	}
	got, err := os.ReadFile(outPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("final file verification failed: err=%v len=%d", err, len(got))
	}
}

func TestMaxBytesNonAlignedRangedBenchmark(t *testing.T) {
	const fullSize = 10 * 1024 * 1024
	const prefixSize = 3*1024*1024 + 12345
	payload, _, err := makePayloadAndHash(fullSize)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}
	prefixSum := sha256.Sum256(payload[:prefixSize])
	wantSHA := hex.EncodeToString(prefixSum[:])

	srv := newRangeTestServer(payload, `"prefix-etag"`, 0, nil)
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "prefix.bin")
	res, err := Download(context.Background(), Config{
		URL:              srv.URL + "/prefix.bin",
		OutputPath:       outPath,
		Interfaces:       testInterfaces()[:1],
		MaxConnsPerIface: 1,
		MaxBytes:         prefixSize,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
	})
	if err != nil {
		t.Fatalf("MaxBytes Download failed: %v", err)
	}
	if res.TotalSize != prefixSize || res.DownloadedBytes != prefixSize {
		t.Fatalf("unexpected sizes: total=%d downloaded=%d want=%d", res.TotalSize, res.DownloadedBytes, prefixSize)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("prefix SHA-256 mismatch: got %s want %s", res.SHA256, wantSHA)
	}
}

func TestLivePerConnectionWorkerTelemetryAndJobRateCap(t *testing.T) {
	const totalSize = 4 * 1024 * 1024
	payload, wantSHA, err := makePayloadAndHash(totalSize)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}

	srv := newRangeTestServer(payload, `"workers-etag"`, 0, nil)
	defer srv.Close()

	// Cap at 4 MiB/s with multiple workers so telemetry ticks fire cleanly in < 1.5s.
	jobBucket := scheduler.NewTokenBucket(4 * 1024 * 1024)
	var sawWorkers bool
	var maxWorkerCount int

	outPath := filepath.Join(t.TempDir(), "workers.bin")
	res, err := Download(context.Background(), Config{
		URL:              srv.URL + "/workers.bin",
		OutputPath:       outPath,
		Interfaces:       testInterfaces(),
		JobBucket:        jobBucket,
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
		OnProgress: func(snap ProgressSnapshot) {
			if len(snap.Workers) > 0 {
				sawWorkers = true
				if len(snap.Workers) > maxWorkerCount {
					maxWorkerCount = len(snap.Workers)
				}
				for _, w := range snap.Workers {
					if w.WorkerID <= 0 || w.InterfaceName == "" || w.State == "" {
						t.Errorf("incomplete worker row: %+v", w)
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("SHA-256 mismatch: got %s want %s", res.SHA256, wantSHA)
	}
	if !sawWorkers || maxWorkerCount == 0 {
		t.Fatalf("expected live ProgressSnapshot.Workers telemetry rows, sawWorkers=%v", sawWorkers)
	}
}

func TestRollingSpeedMeterWindow(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	m := newRollingSpeedMeter(t0)

	// Ramp at 10 MiB/s for 3s, then drop to 2 MiB/s.
	const mib = 1024 * 1024
	total := int64(0)
	for i := 1; i <= 6; i++ { // 3.0s at 0.5s steps, +5 MiB per step (10 MiB/s)
		total += 5 * mib
		spd := m.Sample(t0.Add(time.Duration(i)*500*time.Millisecond), total)
		if math.Abs(spd-float64(10*mib)) > 1e-3 {
			t.Fatalf("step %d expected 10 MiB/s, got %.2f", i, spd)
		}
	}

	// Next 3s at 2 MiB/s (+1 MiB per 0.5s): old 10 MiB/s samples age out of 2.5s window.
	var lastSpd float64
	for i := 7; i <= 12; i++ {
		total += 1 * mib
		lastSpd = m.Sample(t0.Add(time.Duration(i)*500*time.Millisecond), total)
	}
	if math.Abs(lastSpd-float64(2*mib)) > 1e-3 {
		t.Fatalf("expected rolling window decay to 2 MiB/s, got %.2f MiB/s", lastSpd/mib)
	}
}

func TestResumedDownloadInstantaneousSpeedNotInflated(t *testing.T) {
	const totalSize = 12 * 1024 * 1024 // 12 MiB
	payload, wantSHA, err := makePayloadAndHash(totalSize)
	if err != nil {
		t.Fatalf("makePayload: %v", err)
	}

	srv := newRangeTestServer(payload, `"resume-speed-etag"`, 0, nil)
	defer srv.Close()

	wifiOnly := func(rateLimit int64) []InterfaceSpec {
		return []InterfaceSpec{{
			Interface: netif.Interface{
				GUID:         "{IF-WIFI}",
				IfIndex:      12,
				FriendlyName: "Wi-Fi",
				Kind:         netif.KindWiFi,
				LocalIPv4:    net.IPv4(192, 168, 1, 20),
			},
			RateLimitBytesPerSec: rateLimit,
		}}
	}

	outPath := filepath.Join(t.TempDir(), "resumed_speed.bin")

	// Phase 1: Download ~7-8 MiB quickly, then cancel so blocks persist for resume.
	ctx1, cancel1 := context.WithCancel(context.Background())
	var canceled atomic.Bool
	_, err = Download(ctx1, Config{
		URL:              srv.URL + "/resumed_speed.bin",
		OutputPath:       outPath,
		Interfaces:       wifiOnly(6 * 1024 * 1024),
		MaxConnsPerIface: 2,
		CheckpointBytes:  1 * 1024 * 1024,
		ClientFactory:    testClientFactory(srv),
		OnProgress: func(snap ProgressSnapshot) {
			if snap.DownloadedBytes >= 7*1024*1024 && canceled.CompareAndSwap(false, true) {
				cancel1()
			}
		},
	})
	if err == nil {
		t.Fatalf("expected Phase 1 cancel before completion")
	}

	// Phase 2: Resume remaining bytes with strict 1 MiB/s limit. Reported SpeedBps
	// must reflect instantaneous rolling rate (~1 MiB/s), NEVER inflated by the
	// >= 6 MiB resumed prefix, and Combined SpeedBps must equal Wi-Fi SpeedBps.
	var checkedTicks atomic.Int32
	res, err := Download(context.Background(), Config{
		URL:              srv.URL + "/resumed_speed.bin",
		OutputPath:       outPath,
		Interfaces:       wifiOnly(1 * 1024 * 1024),
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory:    testClientFactory(srv),
		OnProgress: func(snap ProgressSnapshot) {
			if len(snap.Interfaces) != 1 {
				t.Errorf("expected 1 interface telemetry entry, got %d", len(snap.Interfaces))
				return
			}
			ifaceSpd := snap.Interfaces[0].SpeedBps
			if math.Abs(snap.SpeedBps-ifaceSpd) > 1e-6 {
				t.Errorf("single-interface Combined SpeedBps (%.2f) != %s SpeedBps (%.2f)",
					snap.SpeedBps, snap.Interfaces[0].Name, ifaceSpd)
			}
			if snap.SpeedBps > 0 {
				checkedTicks.Add(1)
				const maxAllowedBps = 2.5 * 1024 * 1024
				if snap.SpeedBps > maxAllowedBps {
					t.Errorf("resumed download SpeedBps inflated: got %.2f MiB/s (resumed=%d, session=%d)",
						snap.SpeedBps/(1024*1024), snap.ResumedBytes, snap.SessionBytes)
				}
				rem := snap.TotalSize - snap.DownloadedBytes
				if rem > 0 {
					wantETA := float64(rem) / snap.SpeedBps
					if math.Abs(snap.ETASeconds-wantETA) > wantETA*0.02+0.05 {
						t.Errorf("ETA mismatch: got %.2fs want %.2fs", snap.ETASeconds, wantETA)
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Phase 2 resume failed: %v", err)
	}
	if res.ResumedBytes < 4*1024*1024 {
		t.Fatalf("expected >= 4 MiB resumed from Phase 1, got %d bytes", res.ResumedBytes)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("SHA-256 mismatch after resume: got %s want %s", res.SHA256, wantSHA)
	}
	if checkedTicks.Load() < 2 {
		t.Fatalf("expected >= 2 positive speed telemetry ticks during Phase 2, got %d", checkedTicks.Load())
	}
}
