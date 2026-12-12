package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

	"github.com/gorilla/websocket"
	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/queue"
	"github.com/nexora-dl/nexora/internal/testserver"
	"github.com/nexora-dl/nexora/internal/torrent"
)

type staticProber struct{}

func (staticProber) ProbeRTT(_ context.Context) (float64, string, error) {
	return 4.0, "192.168.1.1:80", nil
}

func TestDaemonSecurityAndEndToEndWebSocketXRay(t *testing.T) {
	dir := t.TempDir()
	testSrv := testserver.New(testserver.ChaosConfig{
		Size:               4 * 1024 * 1024,
		Filename:           "daemon-e2e.zip",
		DefaultThrottleBps: 8 * 1024 * 1024,
	})
	defer testSrv.Close()

	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	fakeIface := netif.Interface{
		GUID:         "{DAEMON-TEST-IF}",
		IfIndex:      10,
		FriendlyName: "TestNIC",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return testSrv.HTTP.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "203.0.113.10", RTTMs: 9}}
		},
		RTTProber: staticProber{},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	srv, err := NewServer(Config{
		Port:     0,
		PipeName: fmt.Sprintf("\\\\.\\pipe\\nexora-daemon-test-xray-%d", time.Now().UnixNano()),
		DataDir:  filepath.Join(dir, "data"),
		Version:  "test",
		Manager:  mgr,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	client := &http.Client{Timeout: 5 * time.Second}

	// 1. Security checks: missing token -> 401, wrong token -> 401, bad Origin -> 403, bad Host -> 403.
	resp, err := client.Get(srv.BaseURL() + "/api/v1/health")
	if err != nil {
		t.Fatalf("unauth GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	reqBadTok, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+"/api/v1/health", nil)
	reqBadTok.Header.Set("Authorization", "Bearer wrong-token")
	resp, _ = client.Do(reqBadTok)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad token, got %d", resp.StatusCode)
	}

	reqBadOrigin, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+"/api/v1/health", nil)
	reqBadOrigin.Header.Set("Authorization", "Bearer "+srv.Token())
	reqBadOrigin.Header.Set("Origin", "https://evil.example.com")
	resp, _ = client.Do(reqBadOrigin)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 with evil Origin, got %d", resp.StatusCode)
	}

	reqBadHost, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+"/api/v1/health", nil)
	reqBadHost.Host = "evil.example.com:8080"
	reqBadHost.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, _ = client.Do(reqBadHost)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 with evil Host, got %d", resp.StatusCode)
	}

	// 2. Valid health check -> 200.
	reqOK, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+"/api/v1/health", nil)
	reqOK.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = client.Do(reqOK)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 health, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// 3. Connect authenticated WebSocket before starting job.
	wsURL := fmt.Sprintf("ws://127.0.0.1:%d/api/v1/events?token=%s", srv.Port(), srv.Token())
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WebSocket dial: %v", err)
	}
	defer wsConn.Close()

	// 4. Preflight via API -> Reliability Score.
	preBody, _ := json.Marshal(map[string]string{"url": testSrv.FileURL()})
	reqPre, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/preflight", bytes.NewReader(preBody))
	reqPre.Header.Set("Authorization", "Bearer "+srv.Token())
	reqPre.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(reqPre)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("preflight failed: resp=%v err=%v", resp, err)
	}
	var preOut struct {
		Report struct {
			Score int `json:"score"`
		} `json:"report"`
		Category string `json:"category"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&preOut)
	resp.Body.Close()
	if preOut.Report.Score < 85 || preOut.Category != queue.CategoryArchives {
		t.Fatalf("unexpected preflight output: %+v", preOut)
	}

	// 5. Submit download job via POST /api/v1/jobs and verify WebSocket telemetry + SHA-256.
	addBody, _ := json.Marshal(queue.AddJobRequest{
		URL:              testSrv.FileURL(),
		Filename:         "daemon-e2e.zip",
		ReliabilityScore: preOut.Report.Score,
	})
	reqAdd, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/jobs", bytes.NewReader(addBody))
	reqAdd.Header.Set("Authorization", "Bearer "+srv.Token())
	reqAdd.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(reqAdd)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("add job failed: resp=%v err=%v", resp, err)
	}
	var created queue.Job
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	var sawXRay bool
	var completedJob queue.Job
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, msgBytes, rErr := wsConn.ReadMessage()
		if rErr != nil {
			continue
		}
		var frame struct {
			Type string      `json:"type"`
			Jobs []queue.Job `json:"jobs"`
		}
		if json.Unmarshal(msgBytes, &frame) != nil {
			continue
		}
		for _, j := range frame.Jobs {
			if j.ID == created.ID {
				if len(j.BlockMap) > 0 {
					sawXRay = true
				}
				if j.Status == queue.StatusCompleted {
					completedJob = j
					goto done
				}
			}
		}
	}
done:
	if completedJob.Status != queue.StatusCompleted {
		t.Fatalf("job did not complete over daemon API in time")
	}
	if !sawXRay {
		t.Fatalf("expected WebSocket telemetry frames to include X-Ray block_map")
	}
	if completedJob.SHA256 != testSrv.ExpectedSHA256() {
		t.Fatalf("SHA-256 mismatch: got %s want %s", completedJob.SHA256, testSrv.ExpectedSHA256())
	}
}

func TestDaemonNamedPipeIPCAndRedactionAndRefresh(t *testing.T) {
	const totalSize = 6 * 1024 * 1024
	const seedA uint64 = 0x1122334455667788
	const seedB uint64 = 0x8877665544332211
	wantSHA := testserver.ComputeSHA256(seedA, totalSize)

	var expired atomic.Bool
	var rangeCalls atomic.Int32

	synthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/wrong"):
			serveDaemonSynthRange(w, r, seedB, totalSize, `"wrong-etag"`)
			return
		case strings.HasPrefix(r.URL.Path, "/fresh"):
			if r.Header.Get("Cookie") != "session=fresh-daemon-cookie" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			serveDaemonSynthRange(w, r, seedA, totalSize, `"valid-etag"`)
			return
		default:
			if r.Header.Get("Cookie") != "secret-cookie-val" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if expired.Load() {
				http.Error(w, "expired", http.StatusForbidden)
				return
			}
			rangeHdr := r.Header.Get("Range")
			if rangeHdr == "" || rangeHdr == "bytes=0-0" {
				serveDaemonSynthRange(w, r, seedA, totalSize, `"valid-etag"`)
				return
			}
			const cutoff = 2 * 1024 * 1024
			start, end := parseDaemonRangeOffsets(rangeHdr, totalSize)
			if start >= cutoff || rangeCalls.Add(1) >= 2 {
				expired.Store(true)
				http.Error(w, "expired", http.StatusForbidden)
				return
			}
			expired.Store(true)
			serveDaemonSynthRangeCutoff(w, r, seedA, totalSize, `"valid-etag"`, start, end, cutoff)
		}
	}))
	defer synthSrv.Close()

	dir := t.TempDir()
	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	fakeIface := netif.Interface{
		GUID:         "{DAEMON-IPC-IF}",
		IfIndex:      11,
		FriendlyName: "TestNIC",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return synthSrv.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "203.0.113.22", RTTMs: 6}}
		},
		RTTProber: staticProber{},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	pipeName := fmt.Sprintf("\\\\.\\pipe\\nexora-daemon-test-ipc-%d", time.Now().UnixNano())
	srv, err := NewServer(Config{
		Port:     0,
		PipeName: pipeName,
		DataDir:  filepath.Join(dir, "data"),
		Version:  "test-ipc",
		Manager:  mgr,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	// 1. Ping over ACL-secured Named Pipe.
	ctx := context.Background()
	pingResp, err := ipc.SendPipeRequest(ctx, pipeName, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "pipe-ping-1",
		Type:      ipc.MsgPing,
	}, 5*time.Second)
	if err != nil || !pingResp.OK {
		t.Fatalf("NamedPipe ping failed: resp=%+v err=%v", pingResp, err)
	}

	// 2. Send media_detected with sensitive Cookie over Named Pipe.
	mediaPayload, _ := json.Marshal(ipc.MediaDetectedPayload{
		URL:           synthSrv.URL + "/stream/video.mp4",
		Filename:      "video.mp4",
		MimeType:      "video/mp4",
		ContentLength: totalSize,
		SourcePageURL: "https://media.example.org/watch",
		TabTitle:      "Sample Video",
		Headers:       map[string]string{"Cookie": "media-secret"},
	})
	mediaResp, err := ipc.SendPipeRequest(ctx, pipeName, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "pipe-media-1",
		Type:      ipc.MsgMediaDetected,
		Payload:   mediaPayload,
	}, 5*time.Second)
	if err != nil || !mediaResp.OK {
		t.Fatalf("NamedPipe media_detected failed: resp=%+v err=%v", mediaResp, err)
	}

	// 3. Add download directly with sensitive Cookie over Named Pipe (bypass capture dialog).
	curSettings := mgr.GetSettings()
	curSettings.ConfirmBrowserDownloads = false
	if _, uErr := mgr.UpdateSettings(curSettings); uErr != nil {
		t.Fatalf("disable confirm_browser_downloads for direct test: %v", uErr)
	}
	addPayload, _ := json.Marshal(ipc.AddDownloadPayload{
		URL:           synthSrv.URL + "/old/archive.bin",
		Filename:      "archive.bin",
		SourcePageURL: "https://dl.example.org/files",
		Headers:       map[string]string{"Cookie": "secret-cookie-val"},
	})
	addResp, err := ipc.SendPipeRequest(ctx, pipeName, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "pipe-add-1",
		Type:      ipc.MsgAddDownload,
		Payload:   addPayload,
	}, 5*time.Second)
	if err != nil || !addResp.OK {
		t.Fatalf("NamedPipe add_download failed: resp=%+v err=%v", addResp, err)
	}
	retry := srv.handlePipeMessage(ctx, ipc.Message{Version: ipc.ProtocolVersion, RequestID: "pipe-add-1", Type: ipc.MsgAddDownload, Payload: addPayload})
	if !retry.OK || string(retry.Payload) != string(addResp.Payload) {
		t.Fatalf("idempotent retry returned a different result: first=%+v retry=%+v", addResp, retry)
	}
	if len(mgr.ListJobs()) != 1 {
		t.Fatalf("retry created duplicate jobs: %+v", mgr.ListJobs())
	}
	var added struct {
		JobID    string `json:"job_id"`
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(addResp.Payload, &added); err != nil {
		t.Fatalf("unmarshal add_download job: %v", err)
	}
	if added.JobID == "" {
		t.Fatalf("expected non-empty job_id in add_download response, got %s", string(addResp.Payload))
	}

	// 4. Verify REST /api/v1/jobs and /api/v1/media NEVER leak raw secrets or headers_enc.
	httpClient := &http.Client{Timeout: 5 * time.Second}
	checkNoSecrets := func(path string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+path, nil)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		rawBytes, _ := io.ReadAll(resp.Body)
		body := string(rawBytes)
		for _, forbidden := range []string{"secret-cookie-val", "media-secret", "headers_enc", "HeadersEnc"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("GET %s leaked sensitive field %q in body: %s", path, forbidden, body)
			}
		}
	}
	checkNoSecrets("/api/v1/jobs")
	checkNoSecrets("/api/v1/media")

	// 5. Wait for job to hit StatusNeedsRefresh after simulated 403 expiration.
	deadline := time.Now().Add(8 * time.Second)
	var needsRefresh bool
	for time.Now().Before(deadline) {
		j, ok := mgr.GetJob(added.JobID)
		if ok && j.Status == queue.StatusNeedsRefresh {
			needsRefresh = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !needsRefresh {
		j, _ := mgr.GetJob(added.JobID)
		t.Fatalf("expected job to transition to needs_refresh, got %+v", j)
	}

	// 6. Attempt refresh with wrong-content URL -> must return 409 Conflict.
	wrongBody, _ := json.Marshal(map[string]any{"url": synthSrv.URL + "/wrong/archive.bin"})
	reqWrong, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/jobs/"+added.JobID+"/refresh", bytes.NewReader(wrongBody))
	reqWrong.Header.Set("Authorization", "Bearer "+srv.Token())
	reqWrong.Header.Set("Content-Type", "application/json")
	respWrong, err := httpClient.Do(reqWrong)
	if err != nil {
		t.Fatalf("POST wrong refresh: %v", err)
	}
	respWrong.Body.Close()
	if respWrong.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on mismatched sample SHA-256, got %d", respWrong.StatusCode)
	}

	// 7. Attempt refresh with valid content + fresh Cookie -> must return 200 OK and complete with verified SHA-256.
	freshBody, _ := json.Marshal(map[string]any{
		"url":     synthSrv.URL + "/fresh/archive.bin",
		"headers": map[string]string{"Cookie": "session=fresh-daemon-cookie"},
	})
	reqFresh, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/jobs/"+added.JobID+"/refresh", bytes.NewReader(freshBody))
	reqFresh.Header.Set("Authorization", "Bearer "+srv.Token())
	reqFresh.Header.Set("Content-Type", "application/json")
	respFresh, err := httpClient.Do(reqFresh)
	if err != nil {
		t.Fatalf("POST valid refresh: %v", err)
	}
	respFresh.Body.Close()
	if respFresh.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on valid refresh, got %d", respFresh.StatusCode)
	}

	deadline = time.Now().Add(8 * time.Second)
	var completed queue.Job
	for time.Now().Before(deadline) {
		j, ok := mgr.GetJob(added.JobID)
		if ok && j.Status == queue.StatusCompleted {
			completed = j
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if completed.Status != queue.StatusCompleted {
		j, _ := mgr.GetJob(added.JobID)
		t.Fatalf("refreshed job did not complete over daemon API: %+v", j)
	}
	if completed.SHA256 != wantSHA {
		t.Fatalf("SHA-256 mismatch after daemon refresh: got %s want %s", completed.SHA256, wantSHA)
	}
}

func serveDaemonSynthRange(w http.ResponseWriter, r *http.Request, seed uint64, totalSize int64, etag string) {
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

	start, end := parseDaemonRangeOffsets(rangeHdr, totalSize)
	serveDaemonSynthRangeCutoff(w, r, seed, totalSize, etag, start, end, totalSize)
}

func parseDaemonRangeOffsets(rangeHdr string, totalSize int64) (int64, int64) {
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

func serveDaemonSynthRangeCutoff(w http.ResponseWriter, _ *http.Request, seed uint64, totalSize int64, etag string, start, end, cutoff int64) {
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

func TestDaemonMediaProbeDownloadAndToolsStatus(t *testing.T) {
	const segCount = 4
	segs := make([][]byte, segCount)
	h := sha256.New()
	for i := 0; i < segCount; i++ {
		d := bytes.Repeat([]byte{byte('M' + i)}, 32*1024)
		segs[i] = d
		h.Write(d)
	}
	wantSHA := hex.EncodeToString(h.Sum(nil))

	hlsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/clip/stream.m3u8":
			_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:2.0,\n/clip/s0.ts\n#EXTINF:2.0,\n/clip/s1.ts\n#EXTINF:2.0,\n/clip/s2.ts\n#EXTINF:2.0,\n/clip/s3.ts\n#EXT-X-ENDLIST\n")
		case strings.HasPrefix(r.URL.Path, "/clip/s"):
			idxStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/clip/s"), ".ts")
			idx, _ := strconv.Atoi(idxStr)
			_, _ = w.Write(segs[idx])
		default:
			http.NotFound(w, r)
		}
	}))
	defer hlsSrv.Close()

	dir := t.TempDir()
	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	fakeIface := netif.Interface{
		GUID:         "{DAEMON-MEDIA-IF}",
		IfIndex:      12,
		FriendlyName: "MediaNIC",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return hlsSrv.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "203.0.113.33", RTTMs: 7}}
		},
		RTTProber: staticProber{},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	srv, err := NewServer(Config{
		Port:        0,
		DisablePipe: true,
		DataDir:     filepath.Join(dir, "data"),
		Version:     "test-media",
		Manager:     mgr,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	client := &http.Client{Timeout: 8 * time.Second}

	// 1. GET /api/v1/tools/status
	reqTools, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+"/api/v1/tools/status", nil)
	reqTools.Header.Set("Authorization", "Bearer "+srv.Token())
	respTools, err := client.Do(reqTools)
	if err != nil || respTools.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/tools/status failed: resp=%v err=%v", respTools, err)
	}
	var toolsRep media.ToolsStatusReport
	_ = json.NewDecoder(respTools.Body).Decode(&toolsRep)
	respTools.Body.Close()
	if len(toolsRep.Tools) != 3 {
		t.Fatalf("expected 3 tool statuses (yt-dlp, ffmpeg, ffprobe), got %+v", toolsRep)
	}

	// 2. POST /api/v1/media/probe on native .m3u8 URL
	probeBody, _ := json.Marshal(map[string]any{"url": hlsSrv.URL + "/clip/stream.m3u8"})
	reqProbe, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/media/probe", bytes.NewReader(probeBody))
	reqProbe.Header.Set("Authorization", "Bearer "+srv.Token())
	reqProbe.Header.Set("Content-Type", "application/json")
	respProbe, err := client.Do(reqProbe)
	if err != nil || respProbe.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/media/probe failed: resp=%v err=%v", respProbe, err)
	}
	var info media.MediaInfo
	_ = json.NewDecoder(respProbe.Body).Decode(&info)
	respProbe.Body.Close()
	if info.DirectKind != "hls" || len(info.Formats) == 0 {
		t.Fatalf("expected direct_kind=hls with formats, got %+v", info)
	}

	// 3. POST /api/v1/media/download -> completes with exact SHA-256
	dlBody, _ := json.Marshal(map[string]any{
		"url":            hlsSrv.URL + "/clip/stream.m3u8",
		"title":          "daemon-hls-clip",
		"convert_preset": "original",
	})
	reqDL, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/media/download", bytes.NewReader(dlBody))
	reqDL.Header.Set("Authorization", "Bearer "+srv.Token())
	reqDL.Header.Set("Content-Type", "application/json")
	respDL, err := client.Do(reqDL)
	if err != nil || respDL.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/media/download failed: resp=%v err=%v", respDL, err)
	}
	var created queue.Job
	_ = json.NewDecoder(respDL.Body).Decode(&created)
	respDL.Body.Close()

	deadline := time.Now().Add(8 * time.Second)
	var done queue.Job
	for time.Now().Before(deadline) {
		j, ok := mgr.GetJob(created.ID)
		if ok && j.Status == queue.StatusCompleted {
			done = j
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if done.Status != queue.StatusCompleted {
		j, _ := mgr.GetJob(created.ID)
		t.Fatalf("media job did not complete: %+v", j)
	}
	if done.SHA256 != wantSHA {
		t.Fatalf("media job SHA-256 mismatch: got %s want %s", done.SHA256, wantSHA)
	}
}

func TestDaemonIDMParityBatchTorrentsCategoriesQueues(t *testing.T) {
	testSrv := testserver.New(testserver.ChaosConfig{
		Size:     1 * 1024 * 1024,
		Filename: "batch-item.zip",
	})
	defer testSrv.Close()

	dir := t.TempDir()
	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	torStore, err := torrent.OpenStore(filepath.Join(dir, "torrents.db"))
	if err != nil {
		t.Fatalf("torrent.OpenStore: %v", err)
	}
	defer torStore.Close()

	fakeIface := netif.Interface{
		GUID:         "{DAEMON-IDM-IF}",
		IfIndex:      14,
		FriendlyName: "IDMNIC",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return testSrv.HTTP.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "203.0.113.44", RTTMs: 5}}
		},
		RTTProber: staticProber{},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	torMgr, err := torrent.NewManager(torrent.ManagerOptions{
		Store:          torStore,
		DefaultSaveDir: filepath.Join(dir, "torrents"),
		DiscoverFunc:   func() ([]netif.Interface, error) { return []netif.Interface{fakeIface}, nil },
	})
	if err != nil {
		t.Fatalf("torrent.NewManager: %v", err)
	}
	defer torMgr.Close()

	pipeName := fmt.Sprintf("\\\\.\\pipe\\nexora-daemon-idm-%d", time.Now().UnixNano())
	srv, err := NewServer(Config{
		Port:     0,
		PipeName: pipeName,
		DataDir:  filepath.Join(dir, "data"),
		Version:  "test-idm",
		Manager:  mgr,
		Torrents: torMgr,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	ctx := context.Background()
	httpClient := &http.Client{Timeout: 6 * time.Second}
	doReq := func(method, path string, body any) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.BaseURL()+path, rdr)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 1. Categories & Queues endpoints.
	rCats := doReq(http.MethodGet, "/api/v1/categories", nil)
	rCats.Body.Close()
	if rCats.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/categories status=%d", rCats.StatusCode)
	}
	rSaveCat := doReq(http.MethodPut, "/api/v1/categories", queue.CategoryRule{
		ID:         "isos",
		Name:       "Disk Images",
		Extensions: []string{".iso"},
	})
	rSaveCat.Body.Close()
	if rSaveCat.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/categories status=%d", rSaveCat.StatusCode)
	}

	rQs := doReq(http.MethodGet, "/api/v1/queues", nil)
	rQs.Body.Close()
	if rQs.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/queues status=%d", rQs.StatusCode)
	}
	rSaveQ := doReq(http.MethodPut, "/api/v1/queues", queue.DownloadQueue{
		ID:            "custom-q",
		Name:          "Workday Queue",
		Enabled:       true,
		WindowEnabled: true,
		Days:          []int{1, 2, 3, 4, 5},
		StartHHMM:     "09:00",
		StopHHMM:      "17:00",
		MaxConcurrent: 2,
	})
	rSaveQ.Body.Close()
	if rSaveQ.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/queues status=%d", rSaveQ.StatusCode)
	}

	// 2. IPC add_batch_downloads + get_progress.
	batchPayload, _ := json.Marshal(ipc.AddBatchDownloadsPayload{
		Items: []ipc.AddDownloadPayload{
			{URL: testSrv.FileURL(), Filename: "b1.zip"},
			{URL: testSrv.FileURL(), Filename: "b2.zip"},
		},
	})
	bResp, err := ipc.SendPipeRequest(ctx, pipeName, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "batch-1",
		Type:      ipc.MsgAddBatchDownloads,
		Payload:   batchPayload,
	}, 5*time.Second)
	if err != nil || !bResp.OK {
		t.Fatalf("MsgAddBatchDownloads failed: %+v err=%v", bResp, err)
	}
	var batchResult struct {
		Queued int      `json:"queued"`
		JobIDs []string `json:"job_ids"`
	}
	_ = json.Unmarshal(bResp.Payload, &batchResult)
	if batchResult.Queued != 2 || len(batchResult.JobIDs) != 2 {
		t.Fatalf("expected 2 batch jobs queued, got %+v", batchResult)
	}

	// 3. Live job options update + get_progress IPC.
	newCap := int64(2 * 1024 * 1024)
	rOpt := doReq(http.MethodPut, "/api/v1/jobs/"+batchResult.JobIDs[0]+"/options", queue.JobOptionsPatch{
		SpeedLimitBps: &newCap,
	})
	rOpt.Body.Close()
	if rOpt.StatusCode != http.StatusOK {
		t.Fatalf("PUT job options status=%d", rOpt.StatusCode)
	}

	progResp, err := ipc.SendPipeRequest(ctx, pipeName, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "prog-1",
		Type:      ipc.MsgGetProgress,
	}, 5*time.Second)
	if err != nil || !progResp.OK {
		t.Fatalf("MsgGetProgress failed: %+v err=%v", progResp, err)
	}

	// 4. Confirm torrent endpoints exist & magnet probe works cleanly.
	rMag := doReq(http.MethodPost, "/api/v1/torrents/probe", torrent.AddRequest{
		MagnetOrPath: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=UbuntuTest",
	})
	rMag.Body.Close()
	if rMag.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/torrents/probe status=%d", rMag.StatusCode)
	}
}

func TestDaemonGracefulShutdownWithin3Seconds(t *testing.T) {
	dir := t.TempDir()
	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{{GUID: "{G}", IfIndex: 1, FriendlyName: "Eth", LocalIPv4: net.IPv4(192, 168, 1, 10), IsUp: true}}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "198.51.100.2", RTTMs: 5}}
		},
		RTTProber: staticProber{},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	quitCh := make(chan struct{}, 1)
	dataDir := filepath.Join(dir, "data")
	pipeName := fmt.Sprintf(`\\.\pipe\nexora-daemon-shut-%d`, time.Now().UnixNano())

	srv, err := NewServer(Config{
		Port:     0,
		PipeName: pipeName,
		DataDir:  dataDir,
		Version:  "1.0.1-test",
		Manager:  mgr,
		OnQuit: func() {
			select {
			case quitCh <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()

	// Hold open BOTH a Named Pipe client (simulating idle Chrome Native Host) AND a WebSocket client.
	pipeConn, err := ipc.DialPipe(context.Background(), pipeName, 3*time.Second)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("DialPipe: %v", err)
	}
	defer pipeConn.Close()

	wsURL := fmt.Sprintf("ws://127.0.0.1:%d/api/v1/events?token=%s", srv.Port(), srv.Token())
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("WebSocket dial: %v", err)
	}
	defer wsConn.Close()

	// Trigger authenticated POST /api/v1/shutdown.
	req, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/v1/shutdown", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	httpClient := &http.Client{Timeout: 3 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("POST /api/v1/shutdown: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = srv.Close()
		t.Fatalf("expected 200 on shutdown, got %d", resp.StatusCode)
	}

	select {
	case <-quitCh:
	case <-time.After(1 * time.Second):
		_ = srv.Close()
		t.Fatalf("OnQuit callback did not fire within 1s")
	}

	start := time.Now()
	if err := srv.Close(); err != nil {
		t.Logf("srv.Close returned: %v", err)
	}
	mgr.Close()
	elapsed := time.Since(start)
	if elapsed >= 3*time.Second {
		t.Fatalf("daemon shutdown took %s (>= 3s budget)", elapsed)
	}
	if _, statErr := os.Stat(InfoPath(dataDir)); !os.IsNotExist(statErr) {
		t.Fatalf("expected daemon.json to be removed after clean shutdown")
	}
}
