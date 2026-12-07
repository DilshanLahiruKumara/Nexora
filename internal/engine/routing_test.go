package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
)

func startEngineTestHTTPProxy(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for k, vals := range r.Header {
			if strings.EqualFold(k, "Proxy-Connection") {
				continue
			}
			for _, v := range vals {
				outReq.Header.Add(k, v)
			}
		}
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func startEngineTestSOCKS5Proxy(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen SOCKS5: %v", err)
	}
	var hits atomic.Int64
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()

				var hdr [2]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, int(hdr[1]))
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, 0x00})

				var reqHdr [4]byte
				if _, err := io.ReadFull(c, reqHdr[:]); err != nil || reqHdr[0] != 0x05 || reqHdr[1] != 0x01 {
					return
				}
				var host string
				switch reqHdr[3] {
				case 0x01:
					var ip4 [4]byte
					if _, err := io.ReadFull(c, ip4[:]); err != nil {
						return
					}
					host = net.IP(ip4[:]).String()
				case 0x03:
					var dLen [1]byte
					if _, err := io.ReadFull(c, dLen[:]); err != nil {
						return
					}
					dom := make([]byte, int(dLen[0]))
					if _, err := io.ReadFull(c, dom); err != nil {
						return
					}
					host = string(dom)
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(c, portBuf[:]); err != nil {
					return
				}
				port := int(portBuf[0])<<8 | int(portBuf[1])
				hits.Add(1)
				up, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 4*time.Second)
				if err != nil {
					_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
				go io.Copy(up, c)
				_, _ = io.Copy(c, up)
			}(conn)
		}
	}()

	return "socks5://" + ln.Addr().String(), &hits
}

func TestDownloadThroughCustomHTTPAndSOCKS5Proxy(t *testing.T) {
	const size = 4 * 1024 * 1024
	payload := make([]byte, size)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("rand: %v", err)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	var originHits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"routed-etag"`)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			return
		}
		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		parts := strings.Split(rng, "-")
		if len(parts) == 2 && r.Header.Get("Range") != "" {
			s, _ := strconv.Atoi(parts[0])
			e, _ := strconv.Atoi(parts[1])
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(e-s+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.Copy(w, bytes.NewReader(payload[s:e+1]))
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = io.Copy(w, bytes.NewReader(payload))
	}))
	defer origin.Close()

	httpProxy, httpHits := startEngineTestHTTPProxy(t)
	socksProxy, socksHits := startEngineTestSOCKS5Proxy(t)

	for _, tc := range []struct {
		name     string
		proxyURL string
		hits     *atomic.Int64
	}{
		{name: "http", proxyURL: httpProxy.URL, hits: httpHits},
		{name: "socks5", proxyURL: socksProxy, hits: socksHits},
	} {
		t.Run(tc.name, func(t *testing.T) {
			beforeOrigin := originHits.Load()
			routing := dialer.RoutingConfig{
				Mode:     dialer.RoutingCustomProxy,
				ProxyURL: tc.proxyURL,
			}
			outPath := filepath.Join(t.TempDir(), "routed_"+tc.name+".bin")
			res, err := Download(context.Background(), Config{
				URL:        origin.URL + "/routed.bin",
				OutputPath: outPath,
				Interfaces: []InterfaceSpec{{
					Interface: dialer.VirtualRoutingInterface(routing),
				}},
				MaxConnsPerIface: 2,
				ComputeSHA256:    true,
				Routing:          routing,
			})
			if err != nil {
				t.Fatalf("routed Download (%s) failed: %v", tc.name, err)
			}
			if res.SHA256 != wantSHA {
				t.Fatalf("SHA-256 mismatch (%s): got %s want %s", tc.name, res.SHA256, wantSHA)
			}
			if tc.hits.Load() < 1 {
				t.Fatalf("expected >= 1 connection/request through %s proxy, got %d", tc.name, tc.hits.Load())
			}
			if gotOrigin := originHits.Load() - beforeOrigin; gotOrigin < 2 {
				t.Fatalf("expected >= 2 origin HTTP requests (HEAD + ranges) through %s proxy, got %d", tc.name, gotOrigin)
			}
		})
	}

	// Verify dead/unreachable custom proxy NEVER silently leaks directly to origin.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ephemeral port probe: %v", err)
	}
	deadAddr := "socks5://" + ln.Addr().String()
	_ = ln.Close()
	beforeFail := originHits.Load()
	badRouting := dialer.RoutingConfig{
		Mode:     dialer.RoutingCustomProxy,
		ProxyURL: deadAddr,
	}
	_, err = Download(context.Background(), Config{
		URL:        origin.URL + "/leak-check.bin",
		OutputPath: filepath.Join(t.TempDir(), "leak_check.bin"),
		Interfaces: []InterfaceSpec{{
			Interface: dialer.VirtualRoutingInterface(badRouting),
		}},
		Routing: badRouting,
	})
	if err == nil {
		t.Fatalf("expected Download through dead SOCKS5 proxy to fail closed")
	}
	if originHits.Load() != beforeFail {
		t.Fatalf("dead SOCKS5 proxy leaked direct request to origin!")
	}
}
