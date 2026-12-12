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
