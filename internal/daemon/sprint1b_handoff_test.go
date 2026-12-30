package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/queue"
)

func TestSprint1BHandoffStatusPingErrorCodesAndMediaRouting(t *testing.T) {
	hlsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream/master.m3u8", "/stream-extless":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:2.0,\n/stream/s0.ts\n#EXT-X-ENDLIST\n")
		case "/dash/manifest.mpd":
			w.Header().Set("Content-Type", "application/dash+xml")
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><MPD type="static" mediaPresentationDuration="PT4S"><Period><AdaptationSet mimeType="video/mp4"><Representation id="v1" bandwidth="500000" width="1280" height="720"><SegmentList duration="4"><SegmentURL media="/stream/s0.ts"/></SegmentList></Representation></AdaptationSet></Period></MPD>`)
		case "/stream/s0.ts":
			_, _ = w.Write(make([]byte, 1024))
		case "/file.zip":
			w.Header().Set("Content-Length", "1024")
			_, _ = w.Write(make([]byte, 1024))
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
		GUID:         "{SPRINT1B-IF}",
		IfIndex:      15,
		FriendlyName: "TestNIC",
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
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "203.0.113.55", RTTMs: 5}}
		},
		RTTProber: staticProber{},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	st := mgr.GetSettings()
	st.ConfirmBrowserDownloads = false
	st.ShowTransferPopup = false
	if _, err := mgr.UpdateSettings(st); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	srv, err := NewServer(Config{
		Port:        0,
		DisablePipe: true,
		DataDir:     filepath.Join(dir, "data"),
		Version:     "test-1b",
		Manager:     mgr,
		LaunchPopup: func(_, _, _ string) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	ctx := context.Background()

	// 1. Lightweight ping omits RoutingLabel/job counts while returning ok + version.
	pingResp := srv.handlePipeMessage(ctx, ipc.Message{Version: ipc.ProtocolVersion, RequestID: "p1", Type: ipc.MsgPing})
	if !pingResp.OK {
		t.Fatalf("ping failed: %+v", pingResp)
	}
	var pingPayload ipc.StatusPayload
	if err := json.Unmarshal(pingResp.Payload, &pingPayload); err != nil {
		t.Fatalf("decode ping: %v", err)
	}
	if pingPayload.Status != "ok" || pingPayload.Version != "test-1b" || pingPayload.RoutingLabel != "" {
		t.Fatalf("expected lightweight ping without RoutingLabel, got %+v", pingPayload)
	}

	// 2. Absent handoff lookup.
	absResp := srv.handlePipeMessage(ctx, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "s-abs",
		Type:      ipc.MsgGetHandoffStatus,
		Payload:   ipc.MarshalPayload(ipc.GetHandoffStatusPayload{RequestID: "never-seen"}),
	})
	var absOut ipc.HandoffStatusPayload
	_ = json.Unmarshal(absResp.Payload, &absOut)
	if !absResp.OK || absOut.State != ipc.HandoffStateAbsent {
		t.Fatalf("expected absent state, got resp=%+v out=%+v", absResp, absOut)
	}

	// 3. Excluded download returns typed error_code="excluded" and records rejected status.
	exclResp := srv.handlePipeMessage(ctx, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "req-excl",
		Type:      ipc.MsgAddDownload,
		Payload: ipc.MarshalPayload(ipc.AddDownloadPayload{
			URL:      "https://msedgeextensions.sf.tlu.dl.delivery.mp.microsoft.com/ext.crx",
			Filename: "ext.crx",
		}),
	})
	if exclResp.OK || exclResp.ErrorCode != ipc.ErrCodeExcluded {
		t.Fatalf("expected excluded error_code, got %+v", exclResp)
	}

	// 4. Invalid URL returns typed error_code="invalid_url".
	badURLResp := srv.handlePipeMessage(ctx, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "req-badurl",
		Type:      ipc.MsgAddDownload,
		Payload:   ipc.MarshalPayload(ipc.AddDownloadPayload{URL: "blob:https://example.test/123"}),
	})
	if badURLResp.OK || badURLResp.ErrorCode != ipc.ErrCodeInvalidURL {
		t.Fatalf("expected invalid_url error_code, got %+v", badURLResp)
	}

	// 5. Accepted direct add_download is immediately queryable via get_handoff_status.
	accResp := srv.handlePipeMessage(ctx, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "req-acc",
		Type:      ipc.MsgAddDownload,
		Payload: ipc.MarshalPayload(ipc.AddDownloadPayload{
			URL:      hlsSrv.URL + "/file.zip",
			Filename: "file.zip",
		}),
	})
	if !accResp.OK {
		t.Fatalf("expected accepted add_download, got %+v", accResp)
	}
	stResp := srv.handlePipeMessage(ctx, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "s-acc",
		Type:      ipc.MsgGetHandoffStatus,
		Payload:   ipc.MarshalPayload(ipc.GetHandoffStatusPayload{RequestID: "req-acc"}),
	})
	var stOut ipc.HandoffStatusPayload
	_ = json.Unmarshal(stResp.Payload, &stOut)
	if !stResp.OK || stOut.State != ipc.HandoffStateAccepted || stOut.JobID == "" {
		t.Fatalf("expected accepted handoff with job_id, got %+v", stOut)
	}

	stRej := srv.handlePipeMessage(ctx, ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "s-rej",
		Type:      ipc.MsgGetHandoffStatus,
		Payload:   ipc.MarshalPayload(ipc.GetHandoffStatusPayload{RequestID: "req-excl"}),
	})
	var rejOut ipc.HandoffStatusPayload
	_ = json.Unmarshal(stRej.Payload, &rejOut)
	if !stRej.OK || rejOut.State != ipc.HandoffStateRejected || rejOut.ErrorCode != ipc.ErrCodeExcluded {
		t.Fatalf("expected rejected/excluded status, got %+v", rejOut)
	}

	// 6. add_media_download routes .m3u8, extensionless HLS MIME, and .mpd into AddMediaJob.
	mediaCases := []struct {
		url      string
		mime     string
		wantKind string
	}{
		{hlsSrv.URL + "/stream/master.m3u8", "application/vnd.apple.mpegurl", "hls"},
		{hlsSrv.URL + "/stream-extless", "application/vnd.apple.mpegurl", "hls"},
		{hlsSrv.URL + "/dash/manifest.mpd", "application/dash+xml", "dash"},
	}
	for i, tc := range mediaCases {
		mResp := srv.handlePipeMessage(ctx, ipc.Message{
			Version:   ipc.ProtocolVersion,
			RequestID: fmt.Sprintf("media-%d", i),
			Type:      ipc.MsgAddMediaDownload,
			Payload: ipc.MarshalPayload(ipc.AddMediaDownloadPayload{
				URL:      tc.url,
				Title:    fmt.Sprintf("stream-%d", i),
				MimeType: tc.mime,
				Quality:  "best",
			}),
		})
		if !mResp.OK {
			t.Fatalf("media case %d (%s) failed: %+v", i, tc.url, mResp)
		}
		var out struct {
			JobID     string `json:"job_id"`
			MediaKind string `json:"media_kind"`
		}
		if err := json.Unmarshal(mResp.Payload, &out); err != nil {
			t.Fatalf("decode media response: %v", err)
		}
		if out.JobID == "" || out.MediaKind != tc.wantKind {
			t.Fatalf("media case %d got %+v, want kind=%q", i, out, tc.wantKind)
		}
	}
}

func TestHandoffStatusWaitsForInFlightAdd(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "queue.db")
	// Acquire the write reservation at transaction start so the WAL writer waits
	// instead of failing a read-to-write upgrade with SQLITE_BUSY.
	store, err := queue.OpenStore(dbPath + "?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mgr, err := queue.NewManager(queue.ManagerOptions{Store: store, FallbackDir: dir, RTTProber: staticProber{}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	settings := mgr.GetSettings()
	settings.ConfirmBrowserDownloads = false
	settings.ShowTransferPopup = false
	if _, err = mgr.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{Manager: mgr}, sessionInitiatedJobs: make(map[string]time.Time)}
	// A second WAL connection blocks writes but allows a concurrent lookup
	// to observe an empty table if the status handler skips the request lock.
	blocker, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	conn, err := blocker.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	const id = "in-flight"
	add := make(chan ipc.Response, 1)
	go func() {
		add <- s.handlePipeMessage(context.Background(), ipc.Message{Type: ipc.MsgAddDownload, RequestID: id, Payload: ipc.MarshalPayload(ipc.AddDownloadPayload{URL: "https://example.test/item.zip"})})
	}()
	lock := s.handoffLock(id)
	deadline := time.Now().Add(2 * time.Second)
	for lock.TryLock() {
		lock.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("add did not enter critical section")
		}
		time.Sleep(time.Millisecond)
	}
	status := make(chan ipc.Response, 1)
	go func() {
		status <- s.handlePipeMessage(context.Background(), ipc.Message{Type: ipc.MsgGetHandoffStatus, RequestID: "query", Payload: ipc.MarshalPayload(ipc.GetHandoffStatusPayload{RequestID: id})})
	}()
	select {
	case early := <-status:
		t.Fatalf("lookup escaped uncommitted add: %s", early.Payload)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err = conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if resp := <-add; !resp.OK {
		t.Fatalf("add: %+v", resp)
	}
	select {
	case result := <-status:
		var got ipc.HandoffStatusPayload
		if !result.OK || json.Unmarshal(result.Payload, &got) != nil || got.State != ipc.HandoffStateAccepted || got.RequestID != id || got.JobID == "" {
			t.Fatalf("status: %+v %s", result, result.Payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("lookup blocked after commit")
	}
}
