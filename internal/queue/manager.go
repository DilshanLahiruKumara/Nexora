package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	"github.com/nexora-dl/nexora/internal/storage"
)

// AddJobRequest defines parameters for creating a queued download job.
type AddJobRequest struct {
	URL              string               `json:"url"`
	Filename         string               `json:"filename,omitempty"`
	SaveDir          string               `json:"save_dir,omitempty"`
	Category         string               `json:"category,omitempty"`
	RecipeID         string               `json:"recipe_id,omitempty"`
	Priority         int                  `json:"priority,omitempty"`
	BudgetMode       scheduler.BudgetMode `json:"budget_mode,omitempty"`
	MeteredCapBytes  int64                `json:"metered_cap_bytes,omitempty"`
	MaxConnsPerIface int                  `json:"max_conns_per_iface,omitempty"`
	ScheduledOnly    bool                 `json:"scheduled_only,omitempty"`
	StartPaused      bool                 `json:"start_paused,omitempty"`
	ReliabilityScore int                  `json:"reliability_score,omitempty"`
	ReliabilityGrade string               `json:"reliability_grade,omitempty"`
	TotalSize        int64                `json:"total_size,omitempty"`
}

// InterfaceOverview combines live adapter discovery, probe metrics, and user
// caps/limits for the UI Interfaces view.
type InterfaceOverview struct {
	Interface  netif.Interface    `json:"interface"`
	StableID   string             `json:"stable_id"`
	PublicIP   string             `json:"public_ip,omitempty"`
	RTTMs      float64            `json:"rtt_ms"`
	Counters   netif.ByteCounters `json:"counters"`
	Pref       InterfacePref      `json:"pref"`
	ProbeError string             `json:"probe_error,omitempty"`
}

// ManagerOptions configures a persistent queue Manager.
type ManagerOptions struct {
	Store         *Store
	ClientFactory engine.ClientFactory
	DiscoverFunc  func() ([]netif.Interface, error)
	ProbeFunc     func(context.Context, []netif.Interface, time.Duration) []dialer.ProbeResult
	RTTProber     netif.RTTProber
	PowerExecutor PowerActionExecutor
	Monitor       netif.Monitor
	NowFunc       func() time.Time
	FallbackDir   string
}

type activeRun struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	reason string // "pause" or "cancel"
}

// Manager orchestrates persistent download jobs, recipes, schedules, Polite
// Mode, Boost Budget, and live telemetry.
type Manager struct {
	store         *Store
	clientFactory engine.ClientFactory
	discoverFunc  func() ([]netif.Interface, error)
	probeFunc     func(context.Context, []netif.Interface, time.Duration) []dialer.ProbeResult
	powerExec     PowerActionExecutor
	monitor       netif.Monitor
	nowFunc       func() time.Time

	globalBucket *scheduler.TokenBucket
	polite       *netif.PoliteController

	mu           sync.Mutex
	settings     Settings
	jobs         map[string]*Job
	runs         map[string]*activeRun
	ifaceCache   []InterfaceOverview
	lastProbeAt  time.Time
	hadActiveRun bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewManager initializes a Manager from store and starts its scheduler loop.
func NewManager(opts ManagerOptions) (*Manager, error) {
	if opts.Store == nil {
		return nil, fmt.Errorf("queue.NewManager: Store is required")
	}
	if opts.ClientFactory == nil {
		opts.ClientFactory = dialer.NewBoundDownloadHTTPClient
	}
	if opts.DiscoverFunc == nil {
		opts.DiscoverFunc = netif.DiscoverActiveIPv4
	}
	if opts.ProbeFunc == nil {
		opts.ProbeFunc = dialer.ProbeAll
	}
	if opts.RTTProber == nil {
		opts.RTTProber = dialer.NewGatewayRTTProber()
	}
	if opts.NowFunc == nil {
		opts.NowFunc = time.Now
	}

	st, err := opts.Store.LoadSettings(opts.FallbackDir)
	if err != nil {
		return nil, err
	}
	loadedJobs, err := opts.Store.LoadJobs()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	globalBucket := scheduler.NewTokenBucket(st.GlobalLimitBps)
	polite := netif.NewPoliteController(st.Polite, opts.RTTProber, globalBucket)
	polite.Start(ctx)

	m := &Manager{
		store:         opts.Store,
		clientFactory: opts.ClientFactory,
		discoverFunc:  opts.DiscoverFunc,
		probeFunc:     opts.ProbeFunc,
		powerExec:     opts.PowerExecutor,
		monitor:       opts.Monitor,
		nowFunc:       opts.NowFunc,
		globalBucket:  globalBucket,
		polite:        polite,
		settings:      st,
		jobs:          make(map[string]*Job, len(loadedJobs)),
		runs:          make(map[string]*activeRun),
		ctx:           ctx,
		cancel:        cancel,
	}

	for i := range loadedJobs {
		j := loadedJobs[i]
		if j.Status == StatusActive {
			// Interrupted by previous daemon shutdown: re-queue cleanly for WAL resume.
			j.Status = StatusQueued
			j.SpeedBps = 0
			_ = opts.Store.SaveJob(j)
		}
		m.jobs[j.ID] = &j
	}

	m.wg.Add(1)
	go m.schedulerLoop()
	return m, nil
}

// Close cancels active downloads, persists paused states, and stops background loops.
func (m *Manager) Close() error {
	m.cancel()
	m.polite.Close()
	m.wg.Wait()
	return nil
}

func (m *Manager) schedulerLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	for {
		m.tickSchedule()
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) tickSchedule() {
	m.mu.Lock()
	now := m.nowFunc()
	st := m.settings
	withinWindow := st.Schedule.IsWithinWindow(now)

	// If schedule window is enabled and we exited the window, pause scheduled_only active runs.
	if st.Schedule.Enabled && !withinWindow {
		for id, job := range m.jobs {
			if job.Status == StatusActive && job.ScheduledOnly {
				if ar, ok := m.runs[id]; ok {
					ar.reason = "pause"
					ar.cancel()
				}
			}
		}
	}

	type pendingStart struct {
		job *Job
		run *activeRun
	}
	var toStart []pendingStart

	activeCount := len(m.runs)
	if activeCount < st.MaxConcurrentJobs {
		var candidates []*Job
		for _, job := range m.jobs {
			if job.Status != StatusQueued {
				continue
			}
			if job.ScheduledOnly && st.Schedule.Enabled && !withinWindow {
				continue
			}
			candidates = append(candidates, job)
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].Priority != candidates[j].Priority {
				return candidates[i].Priority > candidates[j].Priority
			}
			return candidates[i].CreatedAt < candidates[j].CreatedAt
		})

		for _, cand := range candidates {
			if activeCount >= st.MaxConcurrentJobs {
				break
			}
			cand.Status = StatusActive
			cand.Error = ""
			cand.UpdatedAt = now.Unix()
			jobCopy := *cand
			_ = m.store.SaveJob(jobCopy)

			runCtx, runCancel := context.WithCancel(m.ctx)
			ar := &activeRun{
				ctx:    runCtx,
				cancel: runCancel,
				done:   make(chan struct{}),
			}
			m.runs[cand.ID] = ar
			m.hadActiveRun = true
			activeCount++
			toStart = append(toStart, pendingStart{job: &jobCopy, run: ar})
		}
	}

	shouldTriggerPostAction := m.hadActiveRun && len(m.runs) == 0 && !m.hasQueuedLocked() && st.PostQueueAction != ActionNone
	if shouldTriggerPostAction {
		m.hadActiveRun = false
	}
	postAction := st.PostQueueAction
	allowPower := st.AllowPowerActions
	m.mu.Unlock()

	for _, item := range toStart {
		m.wg.Add(1)
		go m.executeJob(item.job, item.run)
	}

	if shouldTriggerPostAction {
		exec := m.powerExec
		exec.OptIn = exec.OptIn || allowPower
		_ = exec.Execute(postAction)
	}
}

func (m *Manager) hasQueuedLocked() bool {
	for _, j := range m.jobs {
		if j.Status == StatusQueued {
			return true
		}
	}
	return false
}

func (m *Manager) executeJob(job *Job, ar *activeRun) {
	defer m.wg.Done()
	defer close(ar.done)

	specs, st, recipe := m.buildSpecsForJob(job)
	if len(specs) == 0 {
		m.finishJobRun(job.ID, ar, nil, fmt.Errorf("no enabled active physical IPv4 interfaces available"))
		return
	}

	budget := st.Budget
	if job.BudgetMode != "" {
		budget.Mode = job.BudgetMode
	}
	if job.MeteredCapBytes > 0 {
		budget.MeteredCapBytes = job.MeteredCapBytes
	}
	budget = budget.Normalize()

	maxConns := job.MaxConnsPerIface
	if maxConns <= 0 {
		maxConns = st.MaxConnsPerIface
	}
	if recipe != nil && recipe.MeteredLimitBps > 0 {
		for i := range specs {
			if specs[i].Interface.LikelyMetered && (specs[i].RateLimitBytesPerSec == 0 || specs[i].RateLimitBytesPerSec > recipe.MeteredLimitBps) {
				specs[i].RateLimitBytesPerSec = recipe.MeteredLimitBps
			}
		}
	}

	// Ensure per-job Polite Mode override if requested by recipe.
	if recipe != nil && recipe.PoliteMode && !st.Polite.Enabled {
		cfg := st.Polite
		cfg.Enabled = true
		m.polite.UpdateConfig(cfg)
	}

	var lastPersist time.Time
	res, err := engine.Download(ar.ctx, engine.Config{
		URL:                  job.URL,
		OutputPath:           job.FinalPath,
		Interfaces:           specs,
		ExternalGlobalBucket: m.globalBucket,
		Budget:               budget,
		MaxConnsPerIface:     maxConns,
		ComputeSHA256:        true,
		ClientFactory:        m.clientFactory,
		Monitor:              m.monitor,
		OnProgress: func(snap engine.ProgressSnapshot) {
			m.mu.Lock()
			j, ok := m.jobs[job.ID]
			if ok && j.Status == StatusActive {
				if snap.TotalSize > 0 {
					j.TotalSize = snap.TotalSize
				}
				j.DownloadedBytes = snap.DownloadedBytes
				j.ResumedBytes = snap.ResumedBytes
				j.SpeedBps = snap.SpeedBps
				j.ETASeconds = snap.ETASeconds
				j.TotalSteals = snap.TotalSteals
				j.SingleStream = snap.SingleStreamFallback
				j.Interfaces = snap.Interfaces
				j.BlockMap = snap.BlockMap
				j.UpdatedAt = time.Now().Unix()
				if time.Since(lastPersist) >= 2*time.Second {
					lastPersist = time.Now()
					_ = m.store.SaveJob(*j)
				}
			}
			m.mu.Unlock()
		},
	})

	m.finishJobRun(job.ID, ar, res, err)
}

func (m *Manager) finishJobRun(jobID string, ar *activeRun, res *engine.Result, runErr error) {
	m.mu.Lock()
	delete(m.runs, jobID)
	reason := ar.reason
	j, exists := m.jobs[jobID]
	if !exists {
		m.mu.Unlock()
		return
	}

	now := time.Now().Unix()
	j.SpeedBps = 0
	j.ETASeconds = 0
	j.UpdatedAt = now

	switch {
	case runErr == nil && res != nil:
		j.Status = StatusCompleted
		j.FinalPath = res.FinalPath
		j.Filename = filepath.Base(res.FinalPath)
		j.TotalSize = res.TotalSize
		j.DownloadedBytes = res.DownloadedBytes
		j.ResumedBytes = res.ResumedBytes
		j.TotalSteals = res.TotalSteals
		j.SingleStream = res.SingleStreamFallback
		j.SHA256 = res.SHA256
		j.Error = ""
		j.CompletedAt = now
		// Mark all XRay cells done on final completion.
		for idx := range j.BlockMap {
			if j.BlockMap[idx].State == "pending" || j.BlockMap[idx].State == "active" {
				j.BlockMap[idx].State = "done"
			}
		}

	case errors.Is(runErr, context.Canceled):
		if reason == "cancel" {
			j.Status = StatusCanceled
		} else {
			j.Status = StatusPaused
		}
		j.Error = ""

	default:
		j.Status = StatusFailed
		j.Error = runErr.Error()
	}

	_ = m.store.SaveJob(*j)
	m.mu.Unlock()
}

func (m *Manager) buildSpecsForJob(job *Job) ([]engine.InterfaceSpec, Settings, *Recipe) {
	active, err := m.discoverFunc()
	if err != nil {
		return nil, Settings{}, nil
	}

	var matchedRecipe *Recipe
	if job.RecipeID != "" {
		if recs, rErr := m.store.LoadRecipes(); rErr == nil {
			for i := range recs {
				if recs[i].ID == job.RecipeID {
					r := recs[i]
					matchedRecipe = &r
					break
				}
			}
		}
	}

	m.mu.Lock()
	st := m.settings
	m.mu.Unlock()

	var specs []engine.InterfaceSpec
	for _, ifc := range active {
		id := ifc.StableID()
		pref, hasPref := st.InterfacePrefs[id]
		if hasPref && !pref.Enabled {
			continue
		}
		specs = append(specs, engine.InterfaceSpec{
			Interface:            ifc,
			CapBytes:             pref.CapBytes,
			RateLimitBytesPerSec: pref.RateLimitBps,
		})
	}
	return specs, st, matchedRecipe
}

// Preflight analyzes rawURL using the best active bound interface client and
// returns ReliabilityReport plus auto-categorized destination metadata.
func (m *Manager) Preflight(ctx context.Context, rawURL string) (*engine.ReliabilityReport, string, error) {
	active, err := m.discoverFunc()
	if err != nil || len(active) == 0 {
		return nil, CategoryOther, fmt.Errorf("no active physical IPv4 interface available")
	}

	var client *http.Client
	for _, ifc := range active {
		c, cErr := m.clientFactory(ifc, 12*time.Second)
		if cErr == nil {
			client = c
			break
		}
	}
	if client == nil {
		return nil, CategoryOther, fmt.Errorf("failed to initialize HTTP client for preflight")
	}
	defer client.CloseIdleConnections()

	rep, err := engine.AnalyzeReliability(ctx, client, rawURL, len(active))
	if err != nil {
		return nil, CategoryOther, err
	}
	cat := Categorize(rep.Filename, "")
	return rep, cat, nil
}

// AddJob persists and queues a new download job.
func (m *Manager) AddJob(req AddJobRequest) (Job, error) {
	if strings.TrimSpace(req.URL) == "" {
		return Job{}, fmt.Errorf("url is required")
	}

	m.mu.Lock()
	st := m.settings
	m.mu.Unlock()

	var recipe *Recipe
	if req.RecipeID != "" {
		if recs, err := m.store.LoadRecipes(); err == nil {
			for i := range recs {
				if recs[i].ID == req.RecipeID {
					r := recs[i]
					recipe = &r
					break
				}
			}
		}
	}

	filename := storage.SanitizeFilename(req.Filename)
	if req.Filename == "" {
		filename = storage.ResolveFilename(req.URL, "")
	}
	cat := req.Category
	if cat == "" {
		cat = Categorize(filename, "")
	}

	saveDir := strings.TrimSpace(req.SaveDir)
	if saveDir == "" {
		saveDir = st.DownloadDir
		autoCat := st.AutoCategorize
		if recipe != nil {
			autoCat = recipe.AutoCategorize
		}
		if autoCat && cat != "" {
			saveDir = filepath.Join(saveDir, cat)
		}
	}
	finalPath, err := filepath.Abs(filepath.Join(saveDir, filename))
	if err != nil {
		return Job{}, err
	}

	budgetMode := req.BudgetMode
	meteredCap := req.MeteredCapBytes
	maxConns := req.MaxConnsPerIface
	schedOnly := req.ScheduledOnly
	if recipe != nil {
		if budgetMode == "" {
			budgetMode = recipe.BudgetMode
		}
		if meteredCap == 0 {
			meteredCap = recipe.MeteredCapBytes
		}
		if maxConns == 0 {
			maxConns = recipe.MaxConnsPerIface
		}
		if !schedOnly {
			schedOnly = recipe.ScheduledOnly
		}
	}
	if budgetMode == "" {
		budgetMode = st.Budget.Mode
	}
	if meteredCap == 0 {
		meteredCap = st.Budget.MeteredCapBytes
	}
	if maxConns <= 0 {
		maxConns = st.MaxConnsPerIface
	}

	status := StatusQueued
	if req.StartPaused {
		status = StatusPaused
	}

	now := time.Now().Unix()
	job := Job{
		ID:               newJobID(),
		URL:              strings.TrimSpace(req.URL),
		Filename:         filename,
		FinalPath:        finalPath,
		Category:         cat,
		RecipeID:         req.RecipeID,
		Status:           status,
		Priority:         req.Priority,
		TotalSize:        req.TotalSize,
		ReliabilityScore: req.ReliabilityScore,
		ReliabilityGrade: req.ReliabilityGrade,
		BudgetMode:       budgetMode,
		MeteredCapBytes:  meteredCap,
		MaxConnsPerIface: maxConns,
		ScheduledOnly:    schedOnly,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := m.store.SaveJob(job); err != nil {
		return Job{}, err
	}

	m.mu.Lock()
	jCopy := job
	m.jobs[job.ID] = &jCopy
	m.mu.Unlock()

	return job, nil
}

func (m *Manager) PauseJob(id string) error {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	ar := m.runs[id]
	if ar != nil {
		ar.reason = "pause"
		ar.cancel()
		m.mu.Unlock()
		<-ar.done
		return nil
	}
	if j.Status == StatusQueued {
		j.Status = StatusPaused
		j.UpdatedAt = time.Now().Unix()
		_ = m.store.SaveJob(*j)
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) ResumeJob(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return fmt.Errorf("job %q not found", id)
	}
	if j.Status == StatusCompleted || j.Status == StatusActive {
		return nil
	}
	j.Status = StatusQueued
	j.Error = ""
	j.UpdatedAt = time.Now().Unix()
	return m.store.SaveJob(*j)
}

func (m *Manager) RetryJob(id string) error {
	return m.ResumeJob(id)
}

func (m *Manager) CancelJob(id string) error {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	ar := m.runs[id]
	if ar != nil {
		ar.reason = "cancel"
		ar.cancel()
		m.mu.Unlock()
		<-ar.done
		return nil
	}
	if j.Status != StatusCompleted {
		j.Status = StatusCanceled
		j.UpdatedAt = time.Now().Unix()
		_ = m.store.SaveJob(*j)
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) DeleteJob(id string, deleteFiles bool) error {
	_ = m.CancelJob(id)

	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	finalPath := j.FinalPath
	delete(m.jobs, id)
	m.mu.Unlock()

	if err := m.store.DeleteJob(id); err != nil {
		return err
	}
	if deleteFiles && finalPath != "" {
		_ = os.Remove(storage.NormalizeLongPath(finalPath))
		_ = os.Remove(storage.NormalizeLongPath(storage.TempPathFor(finalPath)))
		_ = storage.RemoveSidecarFiles(storage.JournalPathFor(finalPath))
	}
	return nil
}

func (m *Manager) ReorderJob(id string, priority int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return fmt.Errorf("job %q not found", id)
	}
	j.Priority = priority
	j.UpdatedAt = time.Now().Unix()
	return m.store.SaveJob(*j)
}

func (m *Manager) PauseAll() {
	m.mu.Lock()
	var ids []string
	for id, j := range m.jobs {
		if j.Status == StatusActive || j.Status == StatusQueued {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()

	for _, id := range ids {
		_ = m.PauseJob(id)
	}
}

func (m *Manager) ListJobs() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Status == StatusActive && out[j].Status != StatusActive {
			return true
		}
		if out[j].Status == StatusActive && out[i].Status != StatusActive {
			return false
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

func (m *Manager) GetJob(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

func (m *Manager) ListRecipes() ([]Recipe, error) {
	return m.store.LoadRecipes()
}

func (m *Manager) SaveRecipe(r Recipe) (Recipe, error) {
	if r.ID == "" {
		r.ID = newJobID()
	}
	if strings.TrimSpace(r.Name) == "" {
		return Recipe{}, fmt.Errorf("recipe name is required")
	}
	if err := m.store.SaveRecipe(r); err != nil {
		return Recipe{}, err
	}
	return r, nil
}

func (m *Manager) DeleteRecipe(id string) error {
	return m.store.DeleteRecipe(id)
}

func (m *Manager) GetSettings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

func (m *Manager) UpdateSettings(next Settings) (Settings, error) {
	if next.InterfacePrefs == nil {
		next.InterfacePrefs = make(map[string]InterfacePref)
	}
	if next.MaxConcurrentJobs <= 0 {
		next.MaxConcurrentJobs = 3
	}
	if next.MaxConnsPerIface <= 0 {
		next.MaxConnsPerIface = 8
	}
	if next.DownloadDir == "" {
		next.DownloadDir = m.GetSettings().DownloadDir
	}
	next.Polite = next.Polite.Normalize()
	next.Budget = next.Budget.Normalize()

	if err := m.store.SaveSettings(next); err != nil {
		return Settings{}, err
	}

	m.mu.Lock()
	m.settings = next
	m.mu.Unlock()

	if !next.Polite.Enabled {
		m.globalBucket.SetRate(next.GlobalLimitBps)
	}
	m.polite.UpdateConfig(next.Polite)
	return next, nil
}

// TogglePoliteMode flips Polite Mode on/off and persists settings.
func (m *Manager) TogglePoliteMode() (Settings, error) {
	cur := m.GetSettings()
	cur.Polite.Enabled = !cur.Polite.Enabled
	return m.UpdateSettings(cur)
}

func (m *Manager) PoliteTelemetry() netif.PoliteTelemetry {
	return m.polite.Telemetry()
}

// InterfacesSnapshot returns discovered interfaces enriched with live OS byte
// counters, user preferences, and cached/fresh public IP probe metrics.
func (m *Manager) InterfacesSnapshot(ctx context.Context, reprobe bool) ([]InterfaceOverview, error) {
	active, err := m.discoverFunc()
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	st := m.settings
	needProbe := reprobe || len(m.ifaceCache) == 0 || time.Since(m.lastProbeAt) > 60*time.Second
	cachedByID := make(map[string]InterfaceOverview, len(m.ifaceCache))
	for _, c := range m.ifaceCache {
		cachedByID[c.StableID] = c
	}
	m.mu.Unlock()

	var probeByID map[string]dialer.ProbeResult
	if needProbe && len(active) > 0 {
		pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		results := m.probeFunc(pCtx, active, 4*time.Second)
		cancel()
		probeByID = make(map[string]dialer.ProbeResult, len(results))
		for _, r := range results {
			probeByID[r.Interface.StableID()] = r
		}
	}

	overviews := make([]InterfaceOverview, 0, len(active))
	for _, ifc := range active {
		id := ifc.StableID()
		pref, ok := st.InterfacePrefs[id]
		if !ok {
			pref = InterfacePref{Enabled: true}
		}
		counters, _ := netif.ReadInterfaceBytes(ifc.IfIndex)

		ov := InterfaceOverview{
			Interface: ifc,
			StableID:  id,
			Counters:  counters,
			Pref:      pref,
		}
		if pr, ok := probeByID[id]; ok {
			ov.PublicIP = pr.PublicIP
			ov.RTTMs = pr.RTTMs
			ov.ProbeError = pr.Error
		} else if prev, ok := cachedByID[id]; ok {
			ov.PublicIP = prev.PublicIP
			ov.RTTMs = prev.RTTMs
			ov.ProbeError = prev.ProbeError
		}
		overviews = append(overviews, ov)
	}

	if needProbe {
		m.mu.Lock()
		m.ifaceCache = overviews
		m.lastProbeAt = time.Now()
		m.mu.Unlock()
	}

	return overviews, nil
}

func newJobID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
