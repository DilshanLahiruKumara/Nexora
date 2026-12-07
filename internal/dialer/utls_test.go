package dialer

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
)

func TestNewChromeTLSTransportHTTP11RangeAndBoundDialFn(t *testing.T) {
	payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=10-25" {
			w.Header().Set("Content-Range", "bytes 10-25/62")
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[10:26])
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	var dialCalls atomic.Int32
	transport := NewChromeTLSTransport(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCalls.Add(1)
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}, 10*time.Second, true)

	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/file.bin", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Range", "bytes=10-25")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do over Chrome uTLS: %v", err)
	}
	defer resp.Body.Close()

	if dialCalls.Load() == 0 {
		t.Fatalf("expected custom dialFn to be called")
	}
	if resp.ProtoMajor != 1 || resp.ProtoMinor != 1 {
		t.Fatalf("expected forced HTTP/1.1, got %s", resp.Proto)
	}
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	want := string(payload[10:26])
	if string(body) != want {
		t.Fatalf("range body mismatch: got %q want %q", string(body), want)
	}
}

func TestNewBoundDownloadHTTPClientWithOptionsRejectsZeroIndex(t *testing.T) {
	_, err := NewBoundDownloadHTTPClientWithOptions(netif.Interface{
		FriendlyName: "BadNIC",
		IfIndex:      0,
		LocalIPv4:    net.IPv4(192, 168, 1, 10),
	}, 5*time.Second, ClientOptions{UseChromeTLS: true})
	if err == nil {
		t.Fatalf("expected error for zero IfIndex")
	}
}
