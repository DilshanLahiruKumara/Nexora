package queue

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/testserver"
)

func TestExpiredLinkRefreshIdentityAndResume(t *testing.T) {
	const totalSize = 6 * 1024 * 1024 // 6x 1 MiB blocks
	const seedA uint64 = 0xCAFEBABE11112222
	const seedB uint64 = 0xDEADBEEF99998888
	wantSHA := testserver.ComputeSHA256(seedA, totalSize)

	var expired atomic.Bool
	var rangeCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/wrong"):
			// Same size, DIFFERENT content (must be rejected by 64 KiB sample SHA-256 check).
			serveSynthRange(w, r, seedB, totalSize, `"wrong-etag"`)
			return
		case strings.HasPrefix(r.URL.Path, "/fresh"):
			// Require fresh cookie/auth header to succeed.
			if r.Header.Get("Cookie") != "session=fresh-cookie-xyz" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			serveSynthRange(w, r, seedA, totalSize, `"valid-etag"`)
			return
		default:
			// Original /old endpoint: expires with 403 after serving 2 MiB prefix.
			if r.Header.Get("Cookie") != "session=initial-cookie" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if expired.Load() {
				http.Error(w, "signed URL expired", http.StatusForbidden)
				return
			}
			rangeHdr := r.Header.Get("Range")
			if rangeHdr == "" || rangeHdr == "bytes=0-0" {
				serveSynthRange(w, r, seedA, totalSize, `"valid-etag"`)
				return
			}
			const cutoff = 2 * 1024 * 1024
			start, end := parseRangeOffsets(rangeHdr, totalSize)
			if start >= cutoff || rangeCalls.Add(1) >= 2 {
				expired.Store(true)
				http.Error(w, "signed URL expired", http.StatusForbidden)
				return
			}
			expired.Store(true)
			serveSynthRangeCutoff(w, r, seedA, totalSize, `"valid-etag"`, start, end, cutoff)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	fakeIface := netif.Interface{
		GUID:         "{REFRESH-IF}",
		IfIndex:      10,
		FriendlyName: "RefreshNIC",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := NewManager(ManagerOptions{
		Store:       st,
		FallbackDir: filepath.Join(dir, "dl"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return srv.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "203.0.113.55", RTTMs: 5}}
		},
		RTTProber: &staticRTTProber{rtt: 4},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	job, err := mgr.AddJob(AddJobRequest{
		URL:              srv.URL + "/old/archive.bin",
		Filename:         "archive.bin",
		SourcePageURL:    "https://example.com/downloads",
		MaxConnsPerIface: 1,
		Headers: map[string]string{
			"Cookie": "session=initial-cookie",
		},
	})
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	// Verify headers were DPAPI-encrypted in SQLite and HasAuthHeaders=true.
	if job.HeadersEnc == "" || strings.Contains(job.HeadersEnc, "initial-cookie") || !job.HasAuthHeaders {
		t.Fatalf("expected DPAPI-encrypted headers, got enc=%q hasAuth=%v", job.HeadersEnc, job.HasAuthHeaders)
	}

	// Wait for job to hit 403 and transition to StatusNeedsRefresh.
	deadline := time.Now().Add(8 * time.Second)
	var expiredJob Job
	for time.Now().Before(deadline) {
		j, ok := mgr.GetJob(job.ID)
		if ok && j.Status == StatusNeedsRefresh {
			expiredJob = j
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if expiredJob.Status != StatusNeedsRefresh {
		j, _ := mgr.GetJob(job.ID)
		t.Fatalf("expected job to enter StatusNeedsRefresh, got %+v", j)
	}
	if expiredJob.SampleSHA256 == "" {
		t.Fatalf("expected 64 KiB SampleSHA256 to be recorded on needs_refresh")
	}

	// 1. Refreshing with a mismatched file (same size, different bytes) MUST fail with ErrRefreshIdentityMismatch.
	_, err = mgr.RefreshJob(context.Background(), job.ID, srv.URL+"/wrong/archive.bin", nil)
	if !errors.Is(err, engine.ErrRefreshIdentityMismatch) {
		t.Fatalf("expected ErrRefreshIdentityMismatch for wrong file, got %v", err)
	}

	// 2. Refreshing with the valid /fresh URL + fresh DPAPI cookie must succeed and resume to 100% SHA-256 match.
	refreshed, err := mgr.RefreshJob(context.Background(), job.ID, srv.URL+"/fresh/archive.bin", map[string]string{
		"Cookie": "session=fresh-cookie-xyz",
	})
	if err != nil {
		t.Fatalf("RefreshJob valid failed: %v", err)
	}
	if refreshed.Status != StatusQueued {
		t.Fatalf("expected StatusQueued after refresh, got %s", refreshed.Status)
	}

	deadline = time.Now().Add(8 * time.Second)
	var completed Job
	for time.Now().Before(deadline) {
		j, ok := mgr.GetJob(job.ID)
		if ok && j.Status == StatusCompleted {
			completed = j
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if completed.Status != StatusCompleted {
		j, _ := mgr.GetJob(job.ID)
		t.Fatalf("refreshed job did not complete: %+v", j)
	}
	if completed.SHA256 != wantSHA {
		t.Fatalf("final SHA-256 mismatch after refresh: got %s want %s", completed.SHA256, wantSHA)
	}
	if completed.ResumedBytes <= 0 {
		t.Fatalf("expected ResumedBytes > 0 after refresh resume, got %d", completed.ResumedBytes)
	}
}

func serveSynthRange(w http.ResponseWriter, r *http.Request, seed uint64, totalSize int64, etag string) {
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", "Mon, 07 Dec 2026 00:00:00 GMT")

	rangeHdr := r.Header.Get("Range")
	if rangeHdr == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(totalSize, 10))
		w.WriteHeader(http.StatusOK)
		buf := make([]byte, totalSize)
		testserver.FillRange(seed, 0, buf)
		_, _ = w.Write(buf)
		return
	}

	spec := strings.TrimPrefix(rangeHdr, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	start, _ := strconv.ParseInt(parts[0], 10, 64)
	end := totalSize - 1
	if len(parts) == 2 && parts[1] != "" {
		if e, err := strconv.ParseInt(parts[1], 10, 64); err == nil && e < end {
			end = e
		}
	}
	serveSynthRangeCutoff(w, r, seed, totalSize, etag, start, end, totalSize)
}

func parseRangeOffsets(rangeHdr string, totalSize int64) (int64, int64) {
	spec := strings.TrimPrefix(rangeHdr, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	start, _ := strconv.ParseInt(parts[0], 10, 64)
	end := totalSize - 1
	if len(parts) == 2 && parts[1] != "" {
		if e, err := strconv.ParseInt(parts[1], 10, 64); err == nil && e < end {
			end = e
		}
	}
	return start, end
}

func serveSynthRangeCutoff(w http.ResponseWriter, _ *http.Request, seed uint64, totalSize int64, etag string, start, end, cutoff int64) {
	length := end - start + 1
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)

	writeLen := length
	truncated := false
	if start+writeLen > cutoff {
		writeLen = cutoff - start
		if writeLen < 0 {
			writeLen = 0
		}
		truncated = true
	}
	if writeLen > 0 {
		buf := make([]byte, writeLen)
		testserver.FillRange(seed, start, buf)
		_, _ = w.Write(buf)
	}
	if truncated {
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		panic(http.ErrAbortHandler)
	}
}

var _ = sha256.Size
var _ = hex.EncodeToString
