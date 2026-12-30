package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexora-dl/nexora/internal/storage"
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

func TestSingleStreamAdapterCap(t *testing.T) {
	const capBytes = 256 * 1024
	for _, tc := range []struct {
		name    string
		size    int
		chunked bool
		ok      bool
	}{
		{"known over limit", 2 << 20, false, false},
		{"chunked over limit", 2 << 20, true, false},
		{"exact", capBytes, false, true},
		{"short", 1024, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.chunked {
					w.(http.Flusher).Flush()
				} else {
					w.Header().Set("Content-Length", fmt.Sprint(tc.size))
				}
				_, _ = w.Write(make([]byte, tc.size))
			}))
			defer srv.Close()
			specs := testInterfaces()[:1]
			specs[0].CapBytes = capBytes
			dst := filepath.Join(t.TempDir(), "out.bin")
			var evidence ResumeCapability
			res, err := Download(context.Background(), Config{JobID: "capped", URL: srv.URL, OutputPath: dst, Interfaces: specs, ClientFactory: testClientFactory(srv), OnResumeCapability: func(c ResumeCapability) { evidence = c }})
			if evidence != ResumeSingleStream {
				t.Fatalf("got %q", evidence)
			}
			if tc.ok {
				if err != nil || res.DownloadedBytes != int64(tc.size) {
					t.Fatalf("result=%+v err=%v", res, err)
				}
				return
			}
			if !errors.Is(err, ErrAdapterCap) || res != nil {
				t.Fatalf("result=%+v err=%v", res, err)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatal("published truncated file")
			}
			part, _ := storage.StagingPaths(dst, "capped")
			info, err := os.Stat(part)
			if tc.chunked && (err != nil || info.Size() != capBytes) {
				t.Fatalf("expected exactly %d staged bytes: %v, %v", capBytes, info, err)
			}
			if err == nil && info.Size() > capBytes {
				t.Fatalf("part over budget: %d", info.Size())
			}
		})
	}
}

func TestResumeEvidenceFromHEADAndRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", "10")
			return
		}
		if r.Header.Get("Range") == "bytes=0-0" {
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Range", "bytes 0-9/10")
		w.WriteHeader(206)
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	var evidence []ResumeCapability
	_, err := Download(context.Background(), Config{URL: srv.URL, OutputPath: filepath.Join(t.TempDir(), "test.bin"), Interfaces: testInterfaces()[:1], ClientFactory: testClientFactory(srv), OnResumeCapability: func(c ResumeCapability) { evidence = append(evidence, c) }})
	if err != nil || len(evidence) != 2 || evidence[0] != ResumeAdvertised || evidence[1] != ResumeVerified {
		t.Fatalf("evidence=%v err=%v", evidence, err)
	}
}
