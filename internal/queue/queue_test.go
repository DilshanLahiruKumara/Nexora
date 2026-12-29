package queue

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/testserver"
)

func TestCategorizeAndTimeWindow(t *testing.T) {
	if got := Categorize("ubuntu-24.04.iso", ""); got != CategoryPrograms {
		t.Fatalf("Categorize iso = %q, want %q", got, CategoryPrograms)
	}
	if got := Categorize("concert.mkv", ""); got != CategoryVideos {
		t.Fatalf("Categorize mkv = %q, want %q", got, CategoryVideos)
	}
	if got := Categorize("album.flac", ""); got != CategoryMusic {
		t.Fatalf("Categorize flac = %q, want %q", got, CategoryMusic)
	}
	if got := Categorize("archive.tar.gz", ""); got != CategoryArchives {
		t.Fatalf("Categorize tar.gz = %q, want %q", got, CategoryArchives)
	}
	if got := Categorize("manual.pdf", ""); got != CategoryDocuments {
		t.Fatalf("Categorize pdf = %q, want %q", got, CategoryDocuments)
	}

	// Night Unlimited 00:00 - 08:00
	night := TimeWindow{Enabled: true, StartHHMM: "00:00", EndHHMM: "08:00"}
	if !night.IsWithinWindow(time.Date(2026, 12, 7, 2, 30, 0, 0, time.UTC)) {
		t.Fatalf("02:30 should be inside 00:00-08:00")
	}
	if night.IsWithinWindow(time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)) {
		t.Fatalf("14:00 should be outside 00:00-08:00")
	}

	// Midnight-wrapping 23:00 - 06:00
	wrap := TimeWindow{Enabled: true, StartHHMM: "23:00", EndHHMM: "06:00"}
	if !wrap.IsWithinWindow(time.Date(2026, 12, 7, 23, 45, 0, 0, time.UTC)) {
		t.Fatalf("23:45 should be inside 23:00-06:00")
	}
	if !wrap.IsWithinWindow(time.Date(2026, 12, 7, 5, 15, 0, 0, time.UTC)) {
		t.Fatalf("05:15 should be inside 23:00-06:00")
	}
	if wrap.IsWithinWindow(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("12:00 should be outside 23:00-06:00")
	}
}

func TestPowerActionDryRun(t *testing.T) {
	var called string
	exec := PowerActionExecutor{
		OptIn: false,
		Runner: func(name string, _ ...string) error {
			called = name
			return nil
		},
	}
	if err := exec.Execute(ActionShutdown); err != nil {
		t.Fatalf("Execute without OptIn failed: %v", err)
	}
	if called != "" {
		t.Fatalf("power command must not run when OptIn=false")
	}

	exec.OptIn = true
	if err := exec.Execute(ActionShutdown); err != nil {
		t.Fatalf("Execute with OptIn failed: %v", err)
	}
	if called != "shutdown" {
		t.Fatalf("expected shutdown dry-run call, got %q", called)
	}
}

func TestStorePersistenceAndBuiltinRecipes(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "queue.db")

	st, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	recipes, err := st.LoadRecipes()
	if err != nil || len(recipes) < 4 {
		t.Fatalf("expected >=4 built-in recipes, got %d (err=%v)", len(recipes), err)
	}

	job := Job{
		ID:        "job1",
		URL:       "https://example.com/archive.zip",
		Filename:  "archive.zip",
		FinalPath: filepath.Join(dir, "Archives", "archive.zip"),
		Category:  CategoryArchives,
		Status:    StatusPaused,
		Priority:  5,
	}
	if err := st.SaveJob(job); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	_ = st.Close()

	// Re-open and confirm persistence across restart.
	st2, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenStore: %v", err)
	}
	defer st2.Close()

	jobs, err := st2.LoadJobs()
	if err != nil || len(jobs) != 1 || jobs[0].ID != "job1" || jobs[0].Status != StatusPaused {
		t.Fatalf("unexpected loaded jobs after restart: %+v (err=%v)", jobs, err)
	}
}

func TestManagerLifecycleAutoCategorizeAndSchedule(t *testing.T) {
	dir := t.TempDir()
	srv := testserver.New(testserver.ChaosConfig{
		Size:     4 * 1024 * 1024,
		Filename: "release.zip",
	})
	defer srv.Close()

	st, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	fakeIface := netif.Interface{
		GUID:         "{QUEUE-TEST-IF}",
		IfIndex:      10,
		FriendlyName: "TestNIC",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	var shutdownCalled bool
	mgr, err := NewManager(ManagerOptions{
		Store:       st,
		FallbackDir: filepath.Join(dir, "dl"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return srv.HTTP.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "198.51.100.1", RTTMs: 12}}
		},
		RTTProber: &staticRTTProber{rtt: 5},
		PowerExecutor: PowerActionExecutor{
			OptIn: true,
			Runner: func(_ string, _ ...string) error {
				shutdownCalled = true
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	// Enable post-queue dry-run shutdown hook and preflight check.
	cur := mgr.GetSettings()
	cur.AutoCategorize = true
	cur.PostQueueAction = ActionShutdown
	cur.AllowPowerActions = true
	if _, err := mgr.UpdateSettings(cur); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	rep, cat, err := mgr.Preflight(context.Background(), srv.FileURL())
	if err != nil || rep.Score < 85 || cat != CategoryArchives {
		t.Fatalf("Preflight = (%+v, %q, %v)", rep, cat, err)
	}

	// ScheduledOnly job outside window stays queued, normal job completes and auto-categorizes into Archives/.
	cur = mgr.GetSettings()
	cur.Schedule = TimeWindow{Enabled: true, StartHHMM: "03:00", EndHHMM: "04:00"}
	_, _ = mgr.UpdateSettings(cur)
	mgr.nowFunc = func() time.Time { return time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC) }

	schedJob, err := mgr.AddJob(AddJobRequest{
		URL:           srv.FileURL(),
		Filename:      "night.zip",
		ScheduledOnly: true,
	})
	if err != nil {
		t.Fatalf("AddJob scheduled: %v", err)
	}

	normalJob, err := mgr.AddJob(AddJobRequest{
		URL:      srv.FileURL(),
		Filename: "release.zip",
	})
	if err != nil {
		t.Fatalf("AddJob normal: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	var finished Job
	for time.Now().Before(deadline) {
		j, ok := mgr.GetJob(normalJob.ID)
		if ok && j.Status == StatusCompleted {
			finished = j
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finished.Status != StatusCompleted {
		j, _ := mgr.GetJob(normalJob.ID)
		t.Fatalf("normal job did not complete in time: %+v", j)
	}
	if finished.Category != CategoryArchives || filepath.Base(filepath.Dir(finished.FinalPath)) != CategoryArchives {
		t.Fatalf("expected Archives subfolder, got %q", finished.FinalPath)
	}
	if finished.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("SHA-256 mismatch: got %s want %s", finished.SHA256, srv.ExpectedSHA256())
	}
	if _, err := os.Stat(finished.FinalPath); err != nil {
		t.Fatalf("expected downloaded file at %q: %v", finished.FinalPath, err)
	}

	// Scheduled job must still be queued outside 03:00-04:00.
	sj, _ := mgr.GetJob(schedJob.ID)
	if sj.Status != StatusQueued {
		t.Fatalf("scheduled job should stay queued outside window, got %s", sj.Status)
	}
	_ = shutdownCalled
}

type staticRTTProber struct {
	rtt float64
}

func (s *staticRTTProber) ProbeRTT(_ context.Context) (float64, string, error) {
	return s.rtt, "192.168.1.1:80", nil
}

func TestCustomCategoriesMultiQueueAndJobOptionsAndCompletion(t *testing.T) {
	// 1. Day-of-week & window checks.
	mon := time.Date(2026, 12, 7, 1, 30, 0, 0, time.UTC) // Monday 01:30
	tue := time.Date(2026, 12, 8, 1, 30, 0, 0, time.UTC) // Tuesday 01:30
	q := DownloadQueue{
		ID:            "mon-only",
		Name:          "Monday Night",
		Enabled:       true,
		WindowEnabled: true,
		Days:          []int{int(time.Monday)},
		StartHHMM:     "00:00",
		StopHHMM:      "06:00",
		MaxConcurrent: 2,
	}
	if !q.IsActiveAt(mon) {
		t.Fatalf("expected queue active on Monday 01:30")
	}
	if q.IsActiveAt(tue) {
		t.Fatalf("expected queue inactive on Tuesday")
	}

	// 2. Store + Custom Category Rules + Remember Path + Completion Action + Live JobOptions.
	srv := testserver.New(testserver.ChaosConfig{
		Size:     2 * 1024 * 1024,
		Filename: "custom-model.safetensors",
	})
	defer srv.Close()

	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	customDir := filepath.Join(dir, "AI-Weights")
	fakeIface := netif.Interface{
		GUID:         "{Q-OPT-IF}",
		IfIndex:      15,
		FriendlyName: "Eth",
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(127, 0, 0, 1),
	}

	type openRequest struct{ mode, target string }
	opened := make(chan openRequest, 1)
	mgr, err := NewManager(ManagerOptions{
		Store:       st,
		FallbackDir: filepath.Join(dir, "dl"),
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return srv.HTTP.Client(), nil
		},
		DiscoverFunc: func() ([]netif.Interface, error) {
			return []netif.Interface{fakeIface}, nil
		},
		ProbeFunc: func(_ context.Context, ifaces []netif.Interface, _ time.Duration) []dialer.ProbeResult {
			return []dialer.ProbeResult{{Interface: ifaces[0], PublicIP: "198.51.100.77", RTTMs: 5}}
		},
		RTTProber: &staticRTTProber{rtt: 4},
		OpenPathFunc: func(mode, targetPath string) error {
			opened <- openRequest{mode, targetPath}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	if _, err := mgr.SaveCategory(CategoryRule{
		ID:           "models",
		Name:         "Models",
		Extensions:   []string{".safetensors"},
		SaveDir:      customDir,
		RememberPath: true,
	}); err != nil {
		t.Fatalf("SaveCategory: %v", err)
	}

	// Queue pinned to disabled custom queue stays queued until moved/enabled.
	if _, err := mgr.SaveQueue(DownloadQueue{
		ID:            "weekend",
		Name:          "Weekend",
		Enabled:       false,
		MaxConcurrent: 1,
	}); err != nil {
		t.Fatalf("SaveQueue: %v", err)
	}

	job, err := mgr.AddJob(AddJobRequest{
		URL:              srv.FileURL(),
		Filename:         "custom-model.safetensors",
		QueueID:          "weekend",
		CompletionAction: "open_folder",
		SpeedLimitBps:    8 * 1024 * 1024,
	})
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}
	if job.Category != "Models" || filepath.Dir(job.FinalPath) != customDir {
		t.Fatalf("expected custom category Models in %q, got cat=%q path=%q", customDir, job.Category, job.FinalPath)
	}

	time.Sleep(150 * time.Millisecond)
	if j, _ := mgr.GetJob(job.ID); j.Status != StatusQueued {
		t.Fatalf("expected job in disabled queue to stay queued, got %s", j.Status)
	}

	// Move job live into Main Queue and update speed limit.
	mainQ := "main"
	newCap := int64(16 * 1024 * 1024)
	if _, err := mgr.UpdateJobOptions(job.ID, JobOptionsPatch{
		QueueID:       &mainQ,
		SpeedLimitBps: &newCap,
	}); err != nil {
		t.Fatalf("UpdateJobOptions: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	var done Job
	for time.Now().Before(deadline) {
		j, _ := mgr.GetJob(job.ID)
		if j.Status == StatusCompleted {
			done = j
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if done.Status != StatusCompleted || done.SHA256 != srv.ExpectedSHA256() {
		t.Fatalf("expected completed SHA match, got %+v", done)
	}
	// Completion becomes visible before the manager invokes the shell callback.
	select {
	case got := <-opened:
		if got.mode != "folder" || got.target != done.FinalPath {
			t.Fatalf("expected open_folder completion action for %q, got (%q, %q)", done.FinalPath, got.mode, got.target)
		}
	case <-time.After(time.Until(deadline)):
		t.Fatalf("timed out waiting for open_folder completion action for %q", done.FinalPath)
	}

	// Verify PendingConfirmations flow.
	pc := mgr.QueuePendingConfirmation(AddJobRequest{URL: srv.FileURL(), Filename: "confirm.zip"})
	if pc.SuggestedCat != CategoryArchives || len(mgr.ListPendingConfirmations()) != 1 {
		t.Fatalf("unexpected PendingConfirmation: %+v", pc)
	}
	if !mgr.DismissPendingDownload(pc.ID) || len(mgr.ListPendingConfirmations()) != 0 {
		t.Fatalf("expected pending confirmation dismissal")
	}
}
