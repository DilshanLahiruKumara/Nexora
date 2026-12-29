package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestConcurrentBroadcastDropsStaleFrames(t *testing.T) {
	out := make(chan []byte, 1)
	s := &Server{wsClients: map[*websocket.Conn]chan []byte{nil: out}}
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				s.broadcast([]byte("stale"))
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); s.broadcast([]byte("last")); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber blocked broadcast")
	}
	if len(out) != 1 || string(<-out) != "last" {
		t.Fatal("did not retain newest frame")
	}
}
func TestPopupTrackingExpires(t *testing.T) {
	now := time.Now()
	entries := func() map[string]time.Time { return map[string]time.Time{"old": now.Add(-25 * time.Hour), "new": now} }
	s := Server{sessionInitiatedJobs: entries(), transferViews: entries(), completePopupShown: entries()}
	s.prunePopupState(now)
	for _, m := range []map[string]time.Time{s.sessionInitiatedJobs, s.transferViews, s.completePopupShown} {
		if len(m) != 1 || m["new"] != now {
			t.Fatal(m)
		}
	}
}
func TestBrowserTicketSingleUse(t *testing.T) {
	s := Server{token: "daemon-bearer"}
	issue := s.withSecurity(http.HandlerFunc(s.issueBrowserTicket))
	req := httptest.NewRequest("POST", "http://127.0.0.1/api/v1/browser-ticket", nil)
	rec := httptest.NewRecorder()
	issue.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	rec = httptest.NewRecorder()
	issue.ServeHTTP(rec, req)
	var ticket string
	if json.Unmarshal(rec.Body.Bytes(), &ticket) != nil || ticket == "" || strings.Contains(ticket, s.token) {
		t.Fatal("invalid ticket")
	}
	for _, want := range []int{200, 410} {
		rec = httptest.NewRecorder()
		s.redeemBrowserTicket(rec, httptest.NewRequest("GET", "http://127.0.0.1/browser-launch?view=complete&ticket="+ticket, nil))
		if rec.Code != want || strings.Contains(rec.Body.String(), s.token) != (want == 200) {
			t.Fatal(rec.Code)
		}
	}
}
