package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/queue"
	"github.com/nexora-dl/nexora/internal/testserver"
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
		Port:    0,
		DataDir: filepath.Join(dir, "data"),
		Version: "test",
		Manager: mgr,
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
