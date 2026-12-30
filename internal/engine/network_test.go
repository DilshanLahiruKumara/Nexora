package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/storage"
)

func TestNetworkRetryClassification(t *testing.T) {
	for _, err := range []error{ErrWaitingNetwork, &net.OpError{Op: "dial", Err: errors.New("offline")}, &net.DNSError{Err: "DNS unavailable"}, context.DeadlineExceeded} {
		if !IsTransientNetworkError(fmt.Errorf("preflight: %w", err)) {
			t.Fatal(err)
		}
	}
	for _, err := range []error{nil, ErrEntityMismatch, ErrLinkExpired, context.Canceled, errors.New("disk full")} {
		if IsTransientNetworkError(err) {
			t.Fatal(err)
		}
	}
}

func TestDaemonFilenameUpgradeAndRedirectCredentials(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 1<<20)
	var requests atomic.Int64
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Public") != "ok" {
			t.Errorf("unexpected CDN headers %v", r.Header)
		}
		w.Header().Set("Content-Disposition", "attachment; filename=\"release.zip\"")
		http.ServeContent(w, r, "release.zip", time.Time{}, bytes.NewReader(data))
	}))
	defer cdn.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=abc" || r.Header.Get("Authorization") != "Bearer abc" {
			t.Error("origin missing credentials")
		}
		http.Redirect(w, r, cdn.URL+"/asset", http.StatusFound)
	}))
	defer origin.Close()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := Download(ctx, Config{JobID: "daemon-id", URL: origin.URL, OutputPath: filepath.Join(dir, "f651c217-3364-411f-b16f-c344dfb73540"), Interfaces: testInterfaces(), ClientFactory: testClientFactory(origin), Headers: map[string]string{"Cookie": "session=abc", "Authorization": "Bearer abc", "X-Public": "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() < 2 || result.FinalPath != filepath.Join(dir, "release.zip") || result.FileID == "" {
		t.Fatalf("requests=%d result=%+v", requests.Load(), result)
	}
}

type offlineAfterProbe struct{ http.RoundTripper }

func (rt offlineAfterProbe) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Range") == "bytes=0-0" {
		return rt.RoundTripper.RoundTrip(r)
	}
	return nil, &net.OpError{Op: "dial", Err: errors.New("network offline")}
}

func TestChunkDialLossReturnsWaitingWithJournal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-0/1048576")
		w.WriteHeader(206)
		w.Write([]byte("x"))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dst := filepath.Join(t.TempDir(), "test.zip")
	_, err := Download(ctx, Config{JobID: "offline", URL: srv.URL + "?sig=secret", OutputPath: dst, Interfaces: testInterfaces()[:1], ClientFactory: func(netif.Interface, time.Duration) (*http.Client, error) {
		return &http.Client{Transport: offlineAfterProbe{srv.Client().Transport}}, nil
	}})
	if !errors.Is(err, ErrWaitingNetwork) {
		t.Fatalf("expected waiting for network, got %v", err)
	}
	if !strings.Contains(err.Error(), "network offline") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("missing cause or leaked URL: %v", err)
	}
	part, db := storage.StagingPaths(dst, "offline")
	for _, p := range []string{part, db} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("published incomplete file")
	}
}
