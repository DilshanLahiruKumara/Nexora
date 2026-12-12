package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestStrongETagMismatchRejectedEvenWhenMetadataMatches(t *testing.T) {
	resp := &http.Response{Header: http.Header{"Etag": []string{"\"other\""}, "Last-Modified": []string{"same"}}}
	if err := VerifyEntityMatch(100, "\"primary\"", "same", resp, 100); !errors.Is(err, ErrEntityMismatch) {
		t.Fatalf("expected entity mismatch, got %v", err)
	}
}

func TestSingleStreamRejectsShortCleanEOF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write(make([]byte, 100))
			return
		}
		w.(http.Flusher).Flush() // chunked, clean EOF with fewer bytes than preflight
		_, _ = w.Write([]byte("short"))
	}))
	defer srv.Close()
	_, err := Download(context.Background(), Config{URL: srv.URL, OutputPath: filepath.Join(t.TempDir(), "out.bin"), Interfaces: testInterfaces(), ClientFactory: testClientFactory(srv)})
	if err == nil {
		t.Fatal("accepted short response")
	}
}
