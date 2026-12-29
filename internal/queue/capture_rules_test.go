package queue

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestNormalizeCaptureRulesAndWildcardExclusion(t *testing.T) {
	types := NormalizeCaptureFileTypes([]string{".zip", "MP4", "zip", " .mkv ", "", "exe"})
	wantTypes := []string{"EXE", "MKV", "MP4", "ZIP"}
	if !slices.Equal(types, wantTypes) {
		t.Fatalf("NormalizeCaptureFileTypes = %v, want %v", types, wantTypes)
	}

	sites := NormalizeExcludedSites([]string{
		"https://download.windowsupdate.com/path",
		"*.WindowsUpdate.com",
		"*.windowsupdate.com",
		"http://example.org",
	})
	wantSites := []string{"*.windowsupdate.com", "download.windowsupdate.com", "example.org"}
	if !slices.Equal(sites, wantSites) {
		t.Fatalf("NormalizeExcludedSites = %v, want %v", sites, wantSites)
	}

	patterns := DefaultExcludedSites()
	cases := []struct {
		url  string
		want bool
	}{
		{"https://download.windowsupdate.com/c/msdownload/update.cab", true},
		{"https://au.download.windowsupdate.com/file.exe", true},
		{"https://fe2.update.microsoft.com/v6/ClientWebService", true},
		{"https://windowsupdate.com/test.exe", true},
		{"https://github.com/DilshanLahiruKumara/Nexora/releases/download/v1.1.0/nexora.zip", false},
		{"https://releases.ubuntu.com/24.04/ubuntu.iso", false},
	}
	for _, tc := range cases {
		got := MatchesExcludedSite(tc.url, patterns)
		if got != tc.want {
			t.Errorf("MatchesExcludedSite(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestSettingsCaptureRulesPersistence(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nexora.db")
	st, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	// Fresh defaults
	loaded, err := st.LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings initial: %v", err)
	}
	if !loaded.ConfirmBrowserDownloads || !loaded.ShowTransferPopup || !loaded.ShowCompletePopup {
		t.Fatalf("expected all 3 popup settings default true, got %+v", loaded)
	}
	if !slices.Contains(loaded.CaptureFileTypes, "ZIP") || !slices.Contains(loaded.CaptureFileTypes, "MP4") {
		t.Fatalf("expected ZIP/MP4 in default capture types: %v", loaded.CaptureFileTypes)
	}
	if !slices.Contains(loaded.ExcludedSites, "*.windowsupdate.com") {
		t.Fatalf("expected *.windowsupdate.com in default excluded sites: %v", loaded.ExcludedSites)
	}

	// Simulate legacy DB row without v1.2.0 keys
	if _, err := st.db.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('global', '{"download_dir":"C:\\Downloads","max_concurrent_jobs":4}')`); err != nil {
		t.Fatalf("insert legacy settings: %v", err)
	}
	migrated, err := st.LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings migrated: %v", err)
	}
	if !migrated.ConfirmBrowserDownloads || !migrated.ShowTransferPopup || !migrated.ShowCompletePopup {
		t.Fatalf("legacy migration should default popup toggles to true: %+v", migrated)
	}
	if len(migrated.CaptureFileTypes) == 0 || len(migrated.ExcludedSites) == 0 {
		t.Fatalf("legacy migration should preserve default capture rules")
	}

	// Save explicit v1.2.0 settings including false popup toggle & custom types
	migrated.ShowCompletePopup = false
	migrated.CaptureFileTypes = NormalizeCaptureFileTypes([]string{"tar", ".zst"})
	migrated.ExcludedSites = NormalizeExcludedSites([]string{"*.internal.corp"})
	if err := st.SaveSettings(migrated); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	reloaded, err := st.LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings reloaded: %v", err)
	}
	if reloaded.ShowCompletePopup {
		t.Fatalf("expected ShowCompletePopup=false persisted")
	}
	if !slices.Equal(reloaded.CaptureFileTypes, []string{"TAR", "ZST"}) {
		t.Fatalf("unexpected persisted CaptureFileTypes: %v", reloaded.CaptureFileTypes)
	}
	if !slices.Equal(reloaded.ExcludedSites, []string{"*.internal.corp"}) {
		t.Fatalf("unexpected persisted ExcludedSites: %v", reloaded.ExcludedSites)
	}
}

func TestQueuePendingConfirmationRedirectedGitHubAssetFilename(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	mgr, err := NewManager(ManagerOptions{Store: st})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	ghURL := "https://release-assets.githubusercontent.com/github-production-release-asset/12345/0f08bf78-f20b-4f98-be75-193f4dc74c4f?response-content-disposition=attachment%3B%20filename%3Dnexora-v1.2.0-windows-amd64-portable.zip"
	pc := mgr.QueuePendingConfirmation(AddJobRequest{
		URL:      ghURL,
		Filename: "0f08bf78-f20b-4f98-be75-193f4dc74c4f",
	})

	if pc.SuggestedName != "nexora-v1.2.0-windows-amd64-portable.zip" {
		t.Fatalf("SuggestedName = %q, want nexora-v1.2.0-windows-amd64-portable.zip", pc.SuggestedName)
	}
	if pc.SuggestedCat != CategoryArchives {
		t.Fatalf("SuggestedCat = %q, want %q", pc.SuggestedCat, CategoryArchives)
	}
}

func TestListJobsDeterministicOrdering(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	mgr, err := NewManager(ManagerOptions{Store: st})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	// Seed jobs directly including identical CreatedAt timestamps to exercise tie-breaker.
	mgr.mu.Lock()
	mgr.jobs["job-b"] = &Job{ID: "job-b", Filename: "b.zip", Status: StatusPaused, CreatedAt: 1000}
	mgr.jobs["job-a"] = &Job{ID: "job-a", Filename: "a.zip", Status: StatusCompleted, CreatedAt: 1000, CompletedAt: 5000}
	mgr.jobs["job-e"] = &Job{ID: "job-e", Status: StatusCompleted, CreatedAt: 3000, CompletedAt: 4000}
	mgr.jobs["job-c"] = &Job{ID: "job-c", Filename: "c.zip", Status: StatusPaused, CreatedAt: 2000}
	mgr.jobs["job-d"] = &Job{ID: "job-d", Filename: "d.zip", Status: StatusQueued, CreatedAt: 1000}
	mgr.mu.Unlock()

	wantOrder := []string{"job-c", "job-b", "job-d", "job-a", "job-e"}
	for run := 0; run < 50; run++ {
		got := mgr.ListJobs()
		gotIDs := make([]string, len(got))
		for i, j := range got {
			gotIDs[i] = j.ID
		}
		if !slices.Equal(gotIDs, wantOrder) {
			t.Fatalf("run %d: ListJobs() = %v, want %v", run, gotIDs, wantOrder)
		}
	}
}

func TestBrowserExtensionAndCDNExclusions(t *testing.T) {
	patterns := DefaultExcludedSites()
	cdnCases := []struct {
		url  string
		want bool
	}{
		{"https://msedgeextensions.sf.tlu.dl.delivery.mp.microsoft.com/filestreamingservice/files/odpeamgoacnacdcoejdfdecohgjpmafm_19327.crx", true},
		{"https://edge.msedge.net/updates/extension.crx", true},
		{"https://clients2.google.com/service/update2/crx", true},
		{"https://clients2.googleusercontent.com/crx/blobs/abc/ext.crx", true},
		{"https://update.googleapis.com/service/update2", true},
		{"https://r1---sn-abcd.gvt1.com/edgedl/chrome/extension.crx", true},
		{"https://addons.mozilla.org/firefox/downloads/file/1234/addon.xpi", true},
		{"https://files.addons.mozilla.net/user-media/addons/123.xpi", true},
		{"https://github.com/DilshanLahiruKumara/Nexora/releases/download/v1.3.0/nexora.zip", false},
	}
	for _, tc := range cdnCases {
		if got := MatchesExcludedSite(tc.url, patterns); got != tc.want {
			t.Errorf("MatchesExcludedSite(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}

	artifactCases := []struct {
		url      string
		filename string
		want     bool
	}{
		{"https://example.com/ext.crx?v=1", "", true},
		{"https://example.com/download", "addon.xpi", true},
		{"https://example.com/file.crdownload", "", true},
		{"https://example.com/file.PART", "", true},
		{"https://example.com/blob", "temp.tmp", true},
		{"https://example.com/release/nexora.zip?token=123", "nexora.zip", false},
		{"https://example.com/video.mp4", "video.mp4", false},
		{"https://example.com/setup.exe", "setup.exe", false},
	}
	for _, tc := range artifactCases {
		if got := IsInternalBrowserArtifact(tc.url, tc.filename); got != tc.want {
			t.Errorf("IsInternalBrowserArtifact(%q, %q) = %v, want %v", tc.url, tc.filename, got, tc.want)
		}
	}
}

func TestExcludedSitesMigrationV131(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nexora.db")

	st, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("initial OpenStore: %v", err)
	}
	// Simulate pre-v1.3.1 database without the v1.3.1 migration marker and with old excluded_sites + custom site.
	if _, err := st.db.Exec(`DELETE FROM settings WHERE key = ?;`, excludedSitesMigrationV131Key); err != nil {
		t.Fatalf("delete migration marker: %v", err)
	}
	if _, err := st.db.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('global', '{"download_dir":"C:\\Downloads","excluded_sites":["*.update.microsoft.com","custom.local.example"]}');`); err != nil {
		t.Fatalf("seed pre-v1.3.1 settings: %v", err)
	}
	_ = st.Close()

	// Reopen store: one-time migration must merge new CDNs while preserving custom.local.example.
	st2, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("migrated OpenStore: %v", err)
	}
	loaded, err := st2.LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings after migration: %v", err)
	}
	if !slices.Contains(loaded.ExcludedSites, "custom.local.example") {
		t.Fatalf("migration lost user custom exclusion: %v", loaded.ExcludedSites)
	}
	for _, wantSite := range DefaultExcludedSites() {
		if !slices.Contains(loaded.ExcludedSites, wantSite) {
			t.Fatalf("migration missing default exclusion %q: %v", wantSite, loaded.ExcludedSites)
		}
	}

	// Remove one site explicitly and save; reopening Store must NOT re-add it (one-time migration).
	loaded.ExcludedSites = slices.DeleteFunc(loaded.ExcludedSites, func(s string) bool {
		return s == "addons.mozilla.org"
	})
	if err := st2.SaveSettings(loaded); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	_ = st2.Close()

	st3, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("third OpenStore: %v", err)
	}
	defer st3.Close()
	reloaded, err := st3.LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings third open: %v", err)
	}
	if slices.Contains(reloaded.ExcludedSites, "addons.mozilla.org") {
		t.Fatalf("one-time migration re-added user-removed site: %v", reloaded.ExcludedSites)
	}
}
