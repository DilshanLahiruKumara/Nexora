package queue

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
)

func testQueueStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDeleteJobRequiresOriginalFile(t *testing.T) {
	s := testQueueStore(t)
	dir := t.TempDir()
	stage := filepath.Join(dir, "stage")
	if err := os.WriteFile(stage, []byte("ours"), 0600); err != nil {
		t.Fatal(err)
	}
	path, id, err := storage.FinalizeUnique(stage, filepath.Join(dir, "file"))
	if err != nil {
		t.Fatal(err)
	}
	job := Job{ID: "job", Status: StatusCompleted, FinalPath: path, FileID: id}
	if err := s.SaveJob(job); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.LoadJobs()
	if err != nil || len(jobs) != 1 || jobs[0].FileID != id {
		t.Fatalf("%+v %v", jobs, err)
	}
	m := Manager{store: s, jobs: map[string]*Job{"job": &jobs[0]}}
	if err := os.Rename(path, stage); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteJob("job", true); err == nil {
		t.Fatal("replacement accepted")
	}
	if data, _ := os.ReadFile(path); string(data) != "user" {
		t.Fatal("user file lost")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stage, path); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteJob("job", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("original still present")
	}
}
func TestNetworkWaitBackoffAndPause(t *testing.T) {
	now := time.Now()
	j := &Job{ID: "j", Status: StatusActive, DownloadedBytes: 42}
	m := Manager{jobs: map[string]*Job{"j": j}, store: testQueueStore(t), retries: make(map[string]networkRetry), nowFunc: func() time.Time { return now }}
	for _, delay := range []time.Duration{2, 4, 8, 16, 32, 60, 60} {
		m.finishJobRun("j", &activeRun{}, nil, engine.ErrWaitingNetwork)
		if j.Status != StatusWaitingNetwork || j.RetryCount != 0 || j.DownloadedBytes != 42 || m.retries["j"].due.Sub(now) != delay*time.Second {
			t.Fatalf("%+v %+v", j, m.retries)
		}
	}
	if err := m.PauseJob("j"); err != nil || j.Status != StatusPaused {
		t.Fatalf("%v %+v", err, j)
	}
}
func TestHandoffExpiryAndFlatDefault(t *testing.T) {
	s := testQueueStore(t)
	if DefaultSettings(t.TempDir()).AutoCategorize {
		t.Fatal("flat default expected")
	}
	for _, id := range []string{"new", "old"} {
		if _, _, err := s.BeginBrowserHandoff(id, "payload"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec("UPDATE browser_handoffs SET created_at=unixepoch()-86401 WHERE request_id='old'"); err != nil {
		t.Fatal(err)
	}
	if err := s.pruneHandoffs(); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := s.db.QueryRow("SELECT group_concat(request_id) FROM browser_handoffs").Scan(&id); err != nil || id != "new" {
		t.Fatal(err, id)
	}
}
func TestMediaPlanStripsCredentials(t *testing.T) {
	f := &media.MediaFormat{URL: "https://cdn.test/?signed=secret", HTTPHeaders: map[string]string{"Cookie": "private"}}
	plan, err := sealMediaPlan(MediaJobSpec{VideoFormat: f, AudioFormat: f})
	if err != nil || strings.Contains(plan, "secret") {
		t.Fatal(err)
	}
	raw, err := security.UnprotectString(strings.TrimPrefix(plan, "dpapi:"))
	if err != nil || strings.Contains(raw, "private") || !strings.Contains(raw, "secret") || f.HTTPHeaders["Cookie"] != "private" {
		t.Fatal("invalid protected plan", err)
	}
}
func TestDeleteJobRejectsReplacedPart(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "file")
	part, db := storage.StagingPaths(dst, "job")
	j, err := storage.OpenJournal(db)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.SaveDownload(storage.DownloadRecord{ID: "job", TempPath: part, FinalPath: dst}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(part)
	if err != nil {
		t.Fatal(err)
	}
	err = j.RememberPart("job", f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	j.Close()
	if err := os.Rename(part, part+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	m := Manager{store: testQueueStore(t), jobs: map[string]*Job{"job": {ID: "job", FinalPath: dst, Status: StatusPaused}}}
	if err := m.DeleteJob("job", true); err == nil {
		t.Fatal("removed replacement")
	}
	if b, _ := os.ReadFile(part); string(b) != "user" {
		t.Fatal("lost replacement")
	}
}
func TestSQLiteWaitDoesNotBlockQueueReads(t *testing.T) {
	s := testQueueStore(t)
	s.db.SetMaxOpenConns(1)
	m := Manager{store: s, jobs: map[string]*Job{"job": {ID: "job", Status: StatusPaused}}}
	c, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	before := s.db.Stats().WaitCount
	saved := make(chan error, 1)
	go func() { saved <- m.ReorderJob("job", 42) }()
	until := time.Now().Add(3 * time.Second)
	for s.db.Stats().WaitCount == before {
		if time.Now().After(until) {
			t.Fatal("save never reached database")
		}
		time.Sleep(time.Millisecond)
	}
	read := make(chan int, 1)
	go func() { read <- m.ListJobs()[0].Priority }()
	select {
	case p := <-read:
		if p != 42 {
			t.Fatal(p)
		}
	case <-time.After(time.Second):
		t.Fatal("queue locked during save")
	}
	c.Close()
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
}

func TestCompletedJobClearsSessionHeaders(t *testing.T) {
	s := testQueueStore(t)
	j := &Job{ID: "session", Status: StatusActive, HeadersEnc: "protected", HasAuthHeaders: true}
	m := Manager{store: s, jobs: map[string]*Job{j.ID: j}}
	if err := s.SaveJob(*j); err != nil {
		t.Fatal(err)
	}
	m.finishJobRun(j.ID, &activeRun{}, &engine.Result{FinalPath: "done.zip"}, nil)
	saved, err := s.LoadJobs()
	if err != nil || len(saved) != 1 {
		t.Fatal(err)
	}
	for _, job := range []Job{*j, saved[0]} {
		if job.Status != StatusCompleted || job.HeadersEnc != "" || job.HasAuthHeaders {
			t.Fatal("completed job retained session headers")
		}
	}
}
