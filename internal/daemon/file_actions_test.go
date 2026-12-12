package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/queue"
)

func TestBuildCFHDropPayloadLayout(t *testing.T) {
	samplePath := filepath.Join(t.TempDir(), "Nexora Test.mp4")
	payload, err := BuildCFHDropPayload(samplePath)
	if err != nil {
		t.Fatalf("BuildCFHDropPayload: %v", err)
	}
	if len(payload) < dropFilesHeaderSize+4 {
		t.Fatalf("payload too short: %d", len(payload))
	}

	pFiles := binary.LittleEndian.Uint32(payload[0:4])
	fWide := binary.LittleEndian.Uint32(payload[16:20])
	if pFiles != dropFilesHeaderSize {
		t.Fatalf("expected pFiles=%d, got %d", dropFilesHeaderSize, pFiles)
	}
	if fWide != 1 {
		t.Fatalf("expected fWide=1, got %d", fWide)
	}

	u16Bytes := payload[dropFilesHeaderSize:]
	if len(u16Bytes)%2 != 0 {
		t.Fatalf("odd UTF-16 byte length: %d", len(u16Bytes))
	}
	// Last 4 bytes must be UTF-16 double-null terminator.
	if !bytes.Equal(u16Bytes[len(u16Bytes)-4:], []byte{0, 0, 0, 0}) {
		t.Fatalf("expected double-null UTF-16 terminator, got %v", u16Bytes[len(u16Bytes)-4:])
	}

	var decodedUnits []uint16
	for i := 0; i < len(u16Bytes)-4; i += 2 {
		decodedUnits = append(decodedUnits, binary.LittleEndian.Uint16(u16Bytes[i:i+2]))
	}
	gotPath := string(utf16.Decode(decodedUnits))
	absWant, _ := filepath.Abs(samplePath)
	if gotPath != absWant {
		t.Fatalf("decoded path = %q, want %q", gotPath, absWant)
	}
}

func TestCaptureRulesAndPopupLifecycleAndFileActionValidation(t *testing.T) {
	dir := t.TempDir()
	st, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	dlPayload := bytes.Repeat([]byte("NEXORA"), 512)
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "archive.zip", time.Now(), bytes.NewReader(dlPayload))
	}))
	defer fileSrv.Close()

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store: st,
		ClientFactory: func(_ netif.Interface, timeout time.Duration) (*http.Client, error) {
			return &http.Client{Timeout: timeout}, nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{{IfIndex: 1, FriendlyName: "Loopback"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	var (
		mu       sync.Mutex
		launched []string
	)
	dashboardOpened := false

	srv, err := NewServer(Config{
		Port:        0,
		DataDir:     dir,
		Version:     "1.2.0",
		Manager:     mgr,
		DisablePipe: true,
		OnOpenUI:    func() { dashboardOpened = true },
		LaunchPopup: func(mode, targetID, _ string) error {
			mu.Lock()
			launched = append(launched, mode+":"+targetID)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	// 1. IPC get_capture_rules returns defaults
	rulesResp := srv.handlePipeMessage(context.Background(), ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "r1",
		Type:      ipc.MsgGetCaptureRules,
	})
	if !rulesResp.OK {
		t.Fatalf("MsgGetCaptureRules failed: %s", rulesResp.Error)
	}
	var cr ipc.CaptureRulesPayload
	if err := json.Unmarshal(rulesResp.Payload, &cr); err != nil {
		t.Fatalf("decode CaptureRulesPayload: %v", err)
	}
	if !cr.ConfirmBrowserDownloads || !cr.ShowTransferPopup || len(cr.CaptureFileTypes) == 0 || len(cr.ExcludedSites) == 0 {
		t.Fatalf("unexpected capture rules payload: %+v", cr)
	}

	// 2. IPC add_download triggers standalone capture popup and NEVER opens main dashboard
	addMsgPayload := ipc.MarshalPayload(ipc.AddDownloadPayload{
		URL:      fileSrv.URL + "/archive.zip",
		Filename: "archive.zip",
	})
	addResp := srv.handlePipeMessage(context.Background(), ipc.Message{
		Version:   ipc.ProtocolVersion,
		RequestID: "r2",
		Type:      ipc.MsgAddDownload,
		Payload:   addMsgPayload,
	})
	if !addResp.OK {
		t.Fatalf("MsgAddDownload failed: %s", addResp.Error)
	}
	var addOut struct {
		PendingID string `json:"pending_id"`
		Confirm   bool   `json:"confirm"`
	}
	if err := json.Unmarshal(addResp.Payload, &addOut); err != nil {
		t.Fatalf("decode addResp: %v", err)
	}
	if !addOut.Confirm || addOut.PendingID == "" {
		t.Fatalf("expected pending_id & confirm=true, got %+v", addOut)
	}
	if dashboardOpened {
		t.Fatalf("Main Dashboard MUST NOT open on browser download interception")
	}

	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(launched)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(launched) == 0 || launched[0] != "capture:"+addOut.PendingID {
		mu.Unlock()
		t.Fatalf("expected launch capture:%s, got %v", addOut.PendingID, launched)
	}
	mu.Unlock()

	// 3. GET /api/v1/pending/{id} and POST /api/v1/pending/{id}/confirm
	httpClient := &http.Client{Timeout: 5 * time.Second}
	doReq := func(method, path string, body []byte) *http.Response {
		req, _ := http.NewRequest(method, srv.BaseURL()+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	rPending := doReq(http.MethodGet, "/api/v1/pending/"+addOut.PendingID, nil)
	rPending.Body.Close()
	if rPending.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/pending/{id} status = %d", rPending.StatusCode)
	}

	rConfirm := doReq(http.MethodPost, "/api/v1/pending/"+addOut.PendingID+"/confirm", []byte(`{"start_paused":true}`))
	var confirmedJob queue.Job
	_ = json.NewDecoder(rConfirm.Body).Decode(&confirmedJob)
	rConfirm.Body.Close()
	if rConfirm.StatusCode != http.StatusCreated || confirmedJob.ID == "" {
		t.Fatalf("confirm status=%d job=%+v", rConfirm.StatusCode, confirmedJob)
	}

	// 4. Heartbeat & popout
	rHb := doReq(http.MethodPost, "/api/v1/jobs/"+confirmedJob.ID+"/transfer-heartbeat", nil)
	rHb.Body.Close()
	if rHb.StatusCode != http.StatusOK || !srv.isTransferPopupActive(confirmedJob.ID) {
		t.Fatalf("expected transfer heartbeat active (status=%d)", rHb.StatusCode)
	}

	rPop := doReq(http.MethodPost, "/api/v1/jobs/"+confirmedJob.ID+"/popout", nil)
	rPop.Body.Close()
	if rPop.StatusCode != http.StatusOK {
		t.Fatalf("popout status=%d", rPop.StatusCode)
	}

	// 5. File action validation safely fails on missing/uncompleted file without touching OS shell/clipboard
	for _, ep := range []string{"open-file", "open-with", "copy-file"} {
		resp := doReq(http.MethodPost, "/api/v1/jobs/"+confirmedJob.ID+"/"+ep, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 on missing file for %s, got %d", ep, resp.StatusCode)
		}
	}
	rNotFound := doReq(http.MethodPost, "/api/v1/jobs/does-not-exist/open-file", nil)
	rNotFound.Body.Close()
	if rNotFound.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent job open-file, got %d", rNotFound.StatusCode)
	}
}

func TestIPCRejectsInternalExtensionsAndSystemCDNs(t *testing.T) {
	dir := t.TempDir()
	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	var popupCalls int
	srv, err := NewServer(Config{
		Port:        0,
		DataDir:     filepath.Join(dir, "data"),
		Manager:     mgr,
		DisablePipe: true,
		LaunchPopup: func(_, _, _ string) error {
			popupCalls++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	cases := []ipc.AddDownloadPayload{
		{
			URL:      "https://msedgeextensions.sf.tlu.dl.delivery.mp.microsoft.com/filestreamingservice/files/odpeamgoacnacdcoejdfdecohgjpmafm_19327.crx",
			Filename: "odpeamgoacnacdcoejdfdecohgjpmafm_19327.crx",
		},
		{
			URL:      "https://example.com/updates/pkg.crx?v=2",
			Filename: "pkg.crx",
		},
		{
			URL:      "https://addons.mozilla.org/firefox/downloads/file/999/ext.xpi",
			Filename: "ext.xpi",
		},
	}

	for i, tc := range cases {
		resp := srv.handlePipeMessage(context.Background(), ipc.Message{
			Version:   ipc.ProtocolVersion,
			RequestID: string(rune('a' + i)),
			Type:      ipc.MsgAddDownload,
			Payload:   ipc.MarshalPayload(tc),
		})
		if resp.OK {
			t.Fatalf("case %d: expected rejection of %s, got OK", i, tc.URL)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if popupCalls != 0 {
		t.Fatalf("expected 0 popups for internal browser/CDN downloads, got %d", popupCalls)
	}
}

func TestPopupStormAndDedupGuards(t *testing.T) {
	dir := t.TempDir()
	store, err := queue.OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mgr, err := queue.NewManager(queue.ManagerOptions{
		Store:       store,
		FallbackDir: filepath.Join(dir, "downloads"),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	var mu sync.Mutex
	var launched []string
	srv, err := NewServer(Config{
		Port:        0,
		DataDir:     filepath.Join(dir, "data"),
		Manager:     mgr,
		DisablePipe: true,
		LaunchPopup: func(mode, targetID, _ string) error {
			mu.Lock()
			launched = append(launched, mode+":"+targetID)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Start()
	defer srv.Close()

	waitLen := func(want int) {
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(launched)
			mu.Unlock()
			if n >= want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// 1. Background / startup-recovered job (NOT in sessionInitiatedJobs) MUST NOT spawn complete popup.
	srv.handleJobCompletedNotification(queue.Job{ID: "recovered-job-1"})
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(launched) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 popups for non-session job, got %v", launched)
	}
	mu.Unlock()

	// 2. Session-initiated job shows complete popup AT MOST ONCE.
	srv.markJobSessionInitiated("session-job-1")
	srv.handleJobCompletedNotification(queue.Job{ID: "session-job-1"})
	srv.handleJobCompletedNotification(queue.Job{ID: "session-job-1"})
	waitLen(1)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(launched) != 1 || launched[0] != "complete:session-job-1" {
		mu.Unlock()
		t.Fatalf("expected exactly 1 complete popup for session-job-1, got %v", launched)
	}
	launched = nil
	mu.Unlock()

	// 3. Session-initiated job with active transfer heartbeat MUST NOT spawn a separate complete popup.
	srv.markJobSessionInitiated("session-job-2")
	srv.recordTransferHeartbeat("session-job-2")
	srv.handleJobCompletedNotification(queue.Job{ID: "session-job-2"})
	if !srv.markCompletePopupShownOnce("session-job-2") {
		t.Fatal("display acknowledgment rejected")
	}
	time.Sleep(3200 * time.Millisecond)
	mu.Lock()
	if len(launched) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 separate complete popups while transfer popup active, got %v", launched)
	}
	mu.Unlock()

	// A crashed transfer view must not suppress the completion popup forever.
	srv.markJobSessionInitiated("session-job-3")
	srv.recordTransferHeartbeat("session-job-3")
	srv.handleJobCompletedNotification(queue.Job{ID: "session-job-3"})
	time.Sleep(3200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(launched) != 1 || launched[0] != "complete:session-job-3" {
		t.Fatalf("expected fallback popup, got %v", launched)
	}
}
