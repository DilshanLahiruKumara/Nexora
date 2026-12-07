package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
