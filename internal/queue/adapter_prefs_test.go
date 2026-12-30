package queue

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
)

func adapterTestManager(t *testing.T, mode dialer.RoutingMode, prefs map[string]InterfacePref, adapters ...netif.Interface) *Manager {
	t.Helper()
	discover := func() ([]netif.Interface, error) { return adapters, nil }
	return &Manager{
		store:           testQueueStore(t),
		settings:        Settings{RoutingMode: mode, InterfacePrefs: prefs},
		discoverFunc:    discover,
		discoverAllFunc: discover,
		sysProxyFunc:    func() string { return "" },
	}
}

func testAdapter(id string, index uint32, host byte) netif.Interface {
	return netif.Interface{
		GUID: id, IfIndex: index, FriendlyName: id, IfType: netif.IfTypeIEEE80211, IsUp: true,
		LocalIPv4: net.IPv4(192, 168, host, 2), Gateways: []net.IP{net.IPv4(192, 168, host, 1)},
	}
}

func TestSoleAdapterSwitchedOffStillWorksUnderAuto(t *testing.T) {
	prefs := map[string]InterfacePref{"wifi": {Enabled: false, CapBytes: 1234}}
	m := adapterTestManager(t, dialer.RoutingAuto, prefs, testAdapter("wifi", 12, 1))
	specs, _, _, _, _, err := m.buildSpecsForJob(&Job{})
	if err != nil || len(specs) != 1 || specs[0].Interface.GUID != "wifi" || specs[0].CapBytes != 1234 {
		t.Fatalf("specs=%+v err=%v", specs, err)
	}
}

func TestAllAdaptersSwitchedOffIsNotANetworkOutage(t *testing.T) {
	off := map[string]InterfacePref{"wifi": {}, "lan": {}}
	for name, m := range map[string]*Manager{
		"direct, one adapter": adapterTestManager(t, dialer.RoutingDirectMultiNIC, off, testAdapter("wifi", 12, 1)),
		"auto, two adapters":  adapterTestManager(t, dialer.RoutingAuto, off, testAdapter("wifi", 12, 1), testAdapter("lan", 13, 2)),
	} {
		specs, _, _, _, _, err := m.buildSpecsForJob(&Job{})
		if !errors.Is(err, errAdaptersDisabled) || len(specs) != 0 || engine.IsTransientNetworkError(err) {
			t.Fatalf("%s: specs=%+v err=%v", name, specs, err)
		}
	}
}

func TestSecondAdapterSwitchedOffStaysExcluded(t *testing.T) {
	prefs := map[string]InterfacePref{"lan": {Enabled: false}}
	m := adapterTestManager(t, dialer.RoutingAuto, prefs, testAdapter("wifi", 12, 1), testAdapter("lan", 13, 2))
	specs, _, _, _, _, err := m.buildSpecsForJob(&Job{})
	if err != nil || len(specs) != 1 || specs[0].Interface.GUID != "wifi" {
		t.Fatalf("specs=%+v err=%v", specs, err)
	}
}

func TestOnlyCustomRecipesOverrideSubfolderSetting(t *testing.T) {
	s := testQueueStore(t)
	dir := t.TempDir()
	m := &Manager{store: s, settings: Settings{DownloadDir: dir}, jobs: map[string]*Job{}}
	if err := s.SaveRecipe(Recipe{ID: "mine", Name: "Mine", AutoCategorize: true}); err != nil {
		t.Fatal(err)
	}
	for recipe, want := range map[string]string{
		"max-speed": dir,
		"mine":      filepath.Join(dir, CategoryArchives),
	} {
		job, err := m.prepareJob(AddJobRequest{URL: "https://example.test/a.zip", RecipeID: recipe})
		if err != nil || filepath.Dir(job.FinalPath) != want {
			t.Fatalf("%s: %q %v, want dir %q", recipe, job.FinalPath, err, want)
		}
	}
}

func TestAttemptUsesOneRouteAndPersistsEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-0/1")
		w.WriteHeader(206)
		_, _ = w.Write([]byte{1})
	}))
	defer srv.Close()
	wifi := testAdapter("wifi", 1, 1)
	m := adapterTestManager(t, dialer.RoutingAuto, nil, wifi)
	calls := 0
	m.discoverFunc = func() ([]netif.Interface, error) {
		calls++
		if calls != 1 {
			return []netif.Interface{wifi, testAdapter("second", 2, 2)}, nil
		}
		return []netif.Interface{wifi}, nil
	}
	m.customClientFactory = true
	m.clientFactory = func(i netif.Interface, _ time.Duration) (*http.Client, error) {
		if i.GUID != "wifi" {
			t.Errorf("unexpected interface %v", i)
		}
		return srv.Client(), nil
	}
	m.settings.DownloadDir = t.TempDir()
	j, err := m.prepareJob(AddJobRequest{URL: srv.URL, Filename: "file.bin"})
	if err != nil {
		t.Fatal(err)
	}
	base := m.settings.DownloadDir
	m.settings.DownloadDir = t.TempDir()
	j.Status = StatusActive
	ar := &activeRun{ctx: context.Background(), done: make(chan struct{})}
	m.jobs = map[string]*Job{j.ID: &j}
	m.runs = map[string]*activeRun{j.ID: ar}
	m.wg.Add(1)
	m.executeJob(&j, ar)
	loaded, err := m.store.LoadJobs()
	if err != nil || len(loaded) != 1 {
		t.Fatalf("load %v %v", loaded, err)
	}
	got := loaded[0]
	if calls != 1 || got.Status != StatusCompleted || got.ManagedBase != base || got.AttemptRoute == nil || got.AttemptRoute.EffectiveMode != dialer.RoutingSystemVPN || got.AttemptRoute.Reason != "single_nic_os_default" || got.ResumeCapability != engine.ResumeVerified {
		t.Fatalf("discover=%d job=%+v route=%+v", calls, got, got.AttemptRoute)
	}
}

func TestDisabledAdaptersFailWithoutRetry(t *testing.T) {
	m := adapterTestManager(t, dialer.RoutingDirectMultiNIC, map[string]InterfacePref{"wifi": {}}, testAdapter("wifi", 1, 1))
	j := Job{ID: "config", Status: StatusActive, MaxRetries: 3}
	ar := &activeRun{done: make(chan struct{})}
	m.jobs = map[string]*Job{j.ID: &j}
	m.runs = map[string]*activeRun{j.ID: ar}
	m.wg.Add(1)
	m.executeJob(&j, ar)
	if j.Status != StatusFailed || j.RetryCount != 0 || j.NextRetryAt != 0 || j.Error != errAdaptersDisabled.Error() || j.AttemptRoute == nil || j.AttemptRoute.EffectiveMode != dialer.RoutingDirectMultiNIC {
		t.Fatalf("job=%+v", j)
	}
}

func TestSeedRefreshesOnlyBuiltinDescription(t *testing.T) {
	s := testQueueStore(t)
	original := BuiltinRecipes()[0]
	edited := original
	edited.Description = "old"
	edited.MaxConnsPerIface = 99
	custom := BuiltinRecipes()[1]
	custom.Builtin = false
	custom.Description = "mine"
	for _, r := range []Recipe{edited, custom} {
		if err := s.SaveRecipe(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.seedBuiltinRecipes(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.LoadRecipes()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, r := range rows {
		switch r.ID {
		case original.ID:
			found++
			if r.Description != original.Description || r.MaxConnsPerIface != 99 {
				t.Fatalf("unexpected builtin %+v", r)
			}
		case custom.ID:
			found++
			if r.Description != "mine" || r.Builtin {
				t.Fatalf("overwrote custom %+v", r)
			}
		}
	}
	if found != 2 {
		t.Fatal("missing recipes")
	}
}
