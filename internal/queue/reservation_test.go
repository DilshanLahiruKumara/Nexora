package queue

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentDestinationReservations(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	path := filepath.Join(dir, "file.zip")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{store: store, jobs: make(map[string]*Job)}
	paths := make(chan string, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			job, err := m.reserveAndSaveJob(Job{ID: id, URL: "https://example.test/file.zip", FinalPath: path})
			errs <- err
			paths <- job.FinalPath
		}(id)
	}
	wg.Wait()
	close(errs)
	close(paths)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for p := range paths {
		if p == path || seen[p] {
			t.Fatalf("destination collision: %s", p)
		}
		seen[p] = true
	}
}
