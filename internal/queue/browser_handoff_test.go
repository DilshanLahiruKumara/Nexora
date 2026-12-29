package queue

import (
	"path/filepath"
	"testing"
)

func TestBrowserHandoffReservationPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	exists, _, err := s.BeginBrowserHandoff("request-1", "digest")
	if err != nil || exists {
		t.Fatalf("initial reservation: %v %v", exists, err)
	}
	if err := s.FinishBrowserHandoff("request-1", `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exists, response, err := s.BeginBrowserHandoff("request-1", "digest")
	if err != nil || !exists || response != `{"ok":true}` {
		t.Fatalf("replayed response: %v %q %v", exists, response, err)
	}
	if _, _, err := s.BeginBrowserHandoff("request-1", "different"); err == nil {
		t.Fatal("accepted ID with different payload")
	}
}

func TestBrowserHandoffUncertainDoesNotRetry(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, err := s.BeginBrowserHandoff("request-2", "digest"); err != nil {
		t.Fatal(err)
	}
	exists, response, err := s.BeginBrowserHandoff("request-2", "digest")
	if err != nil || !exists || response != "" {
		t.Fatalf("expected uncertain result: %v %q %v", exists, response, err)
	}
}

func TestBrowserPendingSurvivesManagerRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := NewManager(ManagerOptions{Store: s, FallbackDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := m.QueuePendingConfirmationDurable(AddJobRequest{URL: "https://example.invalid/file.zip", Headers: map[string]string{"Cookie": "secret"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = NewManager(ManagerOptions{Store: s, FallbackDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	restored, ok := m.GetPendingConfirmation(pc.ID)
	if !ok || restored.Request.URL != pc.Request.URL {
		t.Fatalf("pending confirmation not restored: %+v", restored)
	}
	if restored.Request.Headers != nil {
		t.Fatal("credentials exposed through pending API")
	}
}

func TestAtomicBrowserHandoffTransactions(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// 1. Atomic job + handoff acceptance
	job := Job{
		ID:        "job-tx-1",
		URL:       "https://example.invalid/archive.zip",
		Filename:  "archive.zip",
		FinalPath: filepath.Join(dir, "archive.zip"),
		Category:  CategoryArchives,
		Status:    StatusQueued,
	}
	rec, replayed, err := s.CommitBrowserHandoffJob(HandoffRecord{
		RequestID:   "tx-job-1",
		PayloadHash: "hash-a",
		Response:    `{"version":1,"request_id":"tx-job-1","ok":true,"payload":{"job_id":"job-tx-1"}}`,
	}, job)
	if err != nil || replayed || rec.State != "accepted" || rec.JobID != "job-tx-1" {
		t.Fatalf("CommitBrowserHandoffJob = (%+v, %v, %v)", rec, replayed, err)
	}
	// Replay returns existing record without duplicating.
	recReplay, replayed2, err := s.CommitBrowserHandoffJob(HandoffRecord{
		RequestID:   "tx-job-1",
		PayloadHash: "hash-a",
		Response:    `{"other":true}`,
	}, Job{ID: "job-tx-dup", URL: job.URL, Filename: "dup.zip", FinalPath: filepath.Join(dir, "dup.zip"), Category: CategoryArchives})
	if err != nil || !replayed2 || recReplay.JobID != "job-tx-1" {
		t.Fatalf("expected idempotent replay, got (%+v, %v, %v)", recReplay, replayed2, err)
	}
	jobs, _ := s.LoadJobs()
	if len(jobs) != 1 {
		t.Fatalf("expected exactly 1 job row, got %d", len(jobs))
	}

	// 2. Atomic pending + handoff acceptance
	recP, replayedP, err := s.CommitBrowserHandoffPending(HandoffRecord{
		RequestID:   "tx-pend-1",
		PayloadHash: "hash-p",
		Response:    `{"version":1,"request_id":"tx-pend-1","ok":true,"payload":{"pending_id":"pend-1"}}`,
	}, "pend-1", "enc-data")
	if err != nil || replayedP || recP.State != "accepted" || recP.PendingID != "pend-1" {
		t.Fatalf("CommitBrowserHandoffPending = (%+v, %v, %v)", recP, replayedP, err)
	}

	// 3. Rejected decision lookup
	recR, _, err := s.CommitBrowserHandoffRejected(HandoffRecord{
		RequestID:   "tx-rej-1",
		PayloadHash: "hash-r",
		ErrorCode:   "excluded",
		Response:    `{"version":1,"request_id":"tx-rej-1","ok":false,"error_code":"excluded"}`,
	})
	if err != nil || recR.State != "rejected" || recR.ErrorCode != "excluded" {
		t.Fatalf("CommitBrowserHandoffRejected = (%+v, %v)", recR, err)
	}

	got, found, err := s.GetBrowserHandoff("tx-rej-1")
	if err != nil || !found || got.State != "rejected" || got.ErrorCode != "excluded" {
		t.Fatalf("GetBrowserHandoff(tx-rej-1) = (%+v, %v, %v)", got, found, err)
	}
	_, foundMissing, err := s.GetBrowserHandoff("missing-req")
	if err != nil || foundMissing {
		t.Fatalf("expected absent for missing-req, got found=%v err=%v", foundMissing, err)
	}
}
