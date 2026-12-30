package queue

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
	"github.com/nexora-dl/nexora/internal/winshell"
)

// DetectedMedia represents a redacted media stream candidate reported by the
// browser extension for Phase 3 media workflows.
type DetectedMedia struct {
	ID            string            `json:"id"`
	URL           string            `json:"url"`
	Filename      string            `json:"filename,omitempty"`
	MimeType      string            `json:"mime_type,omitempty"`
	ContentLength int64             `json:"content_length,omitempty"`
	SourcePageURL string            `json:"source_page_url,omitempty"`
	TabTitle      string            `json:"tab_title,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"` // sensitive keys redacted
	DetectedAt    int64             `json:"detected_at"`
}

// AddJobRequest defines parameters for creating a queued download job.
type AddJobRequest struct {
	URL                  string               `json:"url"`
	Filename             string               `json:"filename,omitempty"`
	SaveDir              string               `json:"save_dir,omitempty"`
	Category             string               `json:"category,omitempty"`
	RecipeID             string               `json:"recipe_id,omitempty"`
	Priority             int                  `json:"priority,omitempty"`
	BudgetMode           scheduler.BudgetMode `json:"budget_mode,omitempty"`
	MeteredCapBytes      int64                `json:"metered_cap_bytes,omitempty"`
	MaxConnsPerIface     int                  `json:"max_conns_per_iface,omitempty"`
	ScheduledOnly        bool                 `json:"scheduled_only,omitempty"`
	StartPaused          bool                 `json:"start_paused,omitempty"`
	SourcePageURL        string               `json:"source_page_url,omitempty"`
	Headers              map[string]string    `json:"headers,omitempty"`
	ReliabilityScore     int                  `json:"reliability_score,omitempty"`
	ReliabilityGrade     string               `json:"reliability_grade,omitempty"`
	TotalSize            int64                `json:"total_size,omitempty"`
	UseChromeTLS         bool                 `json:"use_chrome_tls,omitempty"`
	QueueID              string               `json:"queue_id,omitempty"`
	Description          string               `json:"description,omitempty"`
	SpeedLimitBps        int64                `json:"speed_limit_bps,omitempty"`
	CompletionAction     string               `json:"completion_action,omitempty"`
	MaxRetries           int                  `json:"max_retries,omitempty"`
	RememberCategoryPath bool                 `json:"remember_category_path,omitempty"`
}

// JobOptionsPatch supports live per-job updates while downloading or paused.
type JobOptionsPatch struct {
	SpeedLimitBps    *int64  `json:"speed_limit_bps,omitempty"`
	CompletionAction *string `json:"completion_action,omitempty"`
	QueueID          *string `json:"queue_id,omitempty"`
	Description      *string `json:"description,omitempty"`
	Category         *string `json:"category,omitempty"`
	MaxRetries       *int    `json:"max_retries,omitempty"`
}

// PendingConfirmation represents a browser-intercepted download awaiting user
// confirmation in the IDM-style Download File Info modal.
type PendingConfirmation struct {
	ID               string        `json:"id"`
	Request          AddJobRequest `json:"request"`
	SuggestedName    string        `json:"suggested_name"`
	SuggestedCat     string        `json:"suggested_category"`
	EstimatedSize    int64         `json:"estimated_size"`
	ReliabilityScore int           `json:"reliability_score,omitempty"`
	ReliabilityGrade string        `json:"reliability_grade,omitempty"`
	CreatedAt        int64         `json:"created_at"`
}

// MediaJobSpec stores resolved video/audio/subtitle track plans for persistent
// multi-interface media queue jobs.
type MediaJobSpec struct {
	SourceURL     string             `json:"source_url"`
	Title         string             `json:"title,omitempty"`
	Kind          string             `json:"kind"` // "hls", "dash", "formats"
	Quality       string             `json:"quality,omitempty"`
	VideoFormat   *media.MediaFormat `json:"video_format,omitempty"`
	AudioFormat   *media.MediaFormat `json:"audio_format,omitempty"`
	SubtitleURL   string             `json:"subtitle_url,omitempty"`
	SubtitleLang  string             `json:"subtitle_lang,omitempty"`
	SubtitleExt   string             `json:"subtitle_ext,omitempty"`
	ConvertPreset string             `json:"convert_preset,omitempty"`
	DurationSec   float64            `json:"duration_sec,omitempty"`
}

// AddMediaJobRequest describes a queued video/audio/HLS/DASH download request.
type AddMediaJobRequest struct {
	URL              string               `json:"url"`
	Title            string               `json:"title,omitempty"`
	MimeType         string               `json:"mime_type,omitempty"`
	SaveDir          string               `json:"save_dir,omitempty"`
	Quality          string               `json:"quality,omitempty"`
	VideoFormatID    string               `json:"video_format_id,omitempty"`
	AudioFormatID    string               `json:"audio_format_id,omitempty"`
	ConvertPreset    string               `json:"convert_preset,omitempty"`
	SubtitleLang     string               `json:"subtitle_lang,omitempty"`
	RecipeID         string               `json:"recipe_id,omitempty"`
	BudgetMode       scheduler.BudgetMode `json:"budget_mode,omitempty"`
	MeteredCapBytes  int64                `json:"metered_cap_bytes,omitempty"`
	MaxConnsPerIface int                  `json:"max_conns_per_iface,omitempty"`
	ScheduledOnly    bool                 `json:"scheduled_only,omitempty"`
	UseChromeTLS     bool                 `json:"use_chrome_tls,omitempty"`
	Headers          map[string]string    `json:"headers,omitempty"`
	PlaylistMode     bool                 `json:"playlist_mode,omitempty"`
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
	Store           *Store
	ClientFactory   engine.ClientFactory
	DiscoverFunc    func() ([]netif.Interface, error)
	DiscoverAllFunc func() ([]netif.Interface, error)
	SysProxyFunc    func() string
	ProbeFunc       func(context.Context, []netif.Interface, time.Duration) []dialer.ProbeResult
	RTTProber       netif.RTTProber
	PowerExecutor   PowerActionExecutor
	OpenPathFunc    func(mode, targetPath string) error
	OnExitDaemon    func()
	Monitor         netif.Monitor
	NowFunc         func() time.Time
	FallbackDir     string
}

type activeRun struct {
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	reason    string // "pause" or "cancel"
	jobBucket *scheduler.TokenBucket
}

// Manager orchestrates persistent download jobs, recipes, schedules, Polite
// Mode, Boost Budget, and live telemetry.
type networkRetry struct {
	due   time.Time
	delay time.Duration
}

type Manager struct {
	persistMu           sync.Mutex
	retries             map[string]networkRetry
	store               *Store
	clientFactory       engine.ClientFactory
	customClientFactory bool
	discoverFunc        func() ([]netif.Interface, error)
	discoverAllFunc     func() ([]netif.Interface, error)
	sysProxyFunc        func() string
	probeFunc           func(context.Context, []netif.Interface, time.Duration) []dialer.ProbeResult
	powerExec           PowerActionExecutor
	openPathFunc        func(mode, targetPath string) error
	onExitDaemon        func()
	onJobCompleted      func(Job)
	monitor             netif.Monitor
	nowFunc             func() time.Time

	globalBucket *scheduler.TokenBucket
	polite       *netif.PoliteController

	mu            sync.Mutex
	settings      Settings
	jobs          map[string]*Job
	runs          map[string]*activeRun
	media         []DetectedMedia
	pendingConfMu sync.Mutex
	pendingConfs  map[string]PendingConfirmation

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
	customClientFactory := opts.ClientFactory != nil
	if opts.ClientFactory == nil {
		opts.ClientFactory = dialer.NewBoundDownloadHTTPClient
	}
	discoverCustom := opts.DiscoverFunc != nil
	if opts.DiscoverFunc == nil {
		opts.DiscoverFunc = netif.DiscoverActiveIPv4
	}
	if opts.DiscoverAllFunc == nil {
		if discoverCustom {
			opts.DiscoverAllFunc = opts.DiscoverFunc
		} else {
			opts.DiscoverAllFunc = netif.DiscoverAllIPv4
		}
	}
	if opts.SysProxyFunc == nil {
		if discoverCustom {
			opts.SysProxyFunc = func() string { return "" }
		} else {
			opts.SysProxyFunc = dialer.EffectiveSystemProxyURL
		}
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
		store:               opts.Store,
		clientFactory:       opts.ClientFactory,
		customClientFactory: customClientFactory,
		discoverFunc:        opts.DiscoverFunc,
		discoverAllFunc:     opts.DiscoverAllFunc,
		sysProxyFunc:        opts.SysProxyFunc,
		probeFunc:           opts.ProbeFunc,
		powerExec:           opts.PowerExecutor,
		openPathFunc:        opts.OpenPathFunc,
		onExitDaemon:        opts.OnExitDaemon,
		monitor:             opts.Monitor,
		retries:             make(map[string]networkRetry),
		nowFunc:             opts.NowFunc,
		globalBucket:        globalBucket,
		polite:              polite,
		settings:            st,
		jobs:                make(map[string]*Job, len(loadedJobs)),
		runs:                make(map[string]*activeRun),
		pendingConfs:        make(map[string]PendingConfirmation),
		ctx:                 ctx,
		cancel:              cancel,
	}

	for i := range loadedJobs {
		j := loadedJobs[i]
		if j.ManagedBase == "" {
			j.ManagedBase = st.DownloadDir
		} // legacy jobs still require containment
		if j.MediaSpecJSON != "" && !strings.HasPrefix(j.MediaSpecJSON, "dpapi:") {
			var legacy MediaJobSpec
			if err := json.Unmarshal([]byte(j.MediaSpecJSON), &legacy); err == nil {
				protected, err := sealMediaPlan(legacy)
				if err != nil {
					cancel()
					return nil, err
				}
				j.MediaSpecJSON = protected
				if err := opts.Store.SaveJob(j); err != nil {
					cancel()
					return nil, err
				}
			}
		}
		if j.Status == StatusActive || j.Status == StatusMuxing {
			// Interrupted by previous daemon shutdown: re-queue cleanly for WAL resume.
			j.Status = StatusQueued
			j.SpeedBps = 0
			j.MuxProgress = 0
			_ = opts.Store.SaveJob(j)
		}
		m.jobs[j.ID] = &j
	}
	if pending, pErr := opts.Store.LoadBrowserPending(); pErr == nil {
		for _, encrypted := range pending {
			if raw, dErr := security.UnprotectString(encrypted); dErr == nil {
				var pc PendingConfirmation
				if json.Unmarshal([]byte(raw), &pc) == nil && pc.ID != "" {
					m.pendingConfs[pc.ID] = pc
				}
			}
		}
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

func (m *Manager) BeginBrowserHandoff(id, digest string) (bool, string, error) {
	return m.store.BeginBrowserHandoff(id, digest)
}

func (m *Manager) FinishBrowserHandoff(id, response string) error {
	return m.store.FinishBrowserHandoff(id, response)
}

func (m *Manager) schedulerLoop() {
	defer m.wg.Done()
	var events <-chan netif.InterfaceEvent
	if mon, ok := m.monitor.(netif.Subscriber); ok {
		ch, stop := mon.Subscribe()
		defer stop()
		events = ch
	}
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	for {
		m.tickSchedule()
		select {
		case <-m.ctx.Done():
			return
		case <-prune.C:
			if err := m.store.pruneHandoffs(); err != nil {
				log.Printf("prune browser handoffs: %v", err)
			}
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			switch ev.Type {
			case netif.EventAdded, netif.EventRecovered, netif.EventAddressChanged:
				m.mu.Lock()
				clear(m.retries)
				m.mu.Unlock()
			}
		case <-ticker.C:
		}
	}
}

func (m *Manager) tickSchedule() {
	queues, _ := m.store.LoadQueues()
	qMap := make(map[string]DownloadQueue, len(queues))
	for _, q := range queues {
		qMap[q.ID] = q
	}

	m.mu.Lock()
	now := m.nowFunc()
	st := m.settings
	withinWindow := st.Schedule.IsWithinWindow(now)

	// Pause active jobs whose named queue exited its window or became disabled,
	// as well as legacy scheduled_only jobs outside global schedule.
	for id, job := range m.jobs {
		if job.Status != StatusActive {
			continue
		}
		qID := job.QueueID
		if qID == "" {
			qID = "main"
		}
		if q, ok := qMap[qID]; ok && !q.IsActiveAt(now) {
			if ar, running := m.runs[id]; running {
				ar.reason = "pause"
				ar.cancel()
			}
			continue
		}
		if job.ScheduledOnly && st.Schedule.Enabled && !withinWindow {
			if ar, ok := m.runs[id]; ok {
				ar.reason = "pause"
				ar.cancel()
			}
		}
	}

	type pendingStart struct {
		job *Job
		run *activeRun
	}
	var toStart []pendingStart

	activeByQueue := make(map[string]int)
	for id := range m.runs {
		if j, ok := m.jobs[id]; ok {
			qID := j.QueueID
			if qID == "" {
				qID = "main"
			}
			activeByQueue[qID]++
		}
	}

	activeCount := len(m.runs)
	if activeCount < st.MaxConcurrentJobs {
		var candidates []*Job
		for _, job := range m.jobs {
			if job.Status != StatusQueued && (job.Status != StatusWaitingNetwork || now.Before(m.retries[job.ID].due)) {
				continue
			}
			qID := job.QueueID
			if qID == "" {
				qID = "main"
			}
			if q, ok := qMap[qID]; ok {
				if !q.IsActiveAt(now) {
					continue
				}
				maxQ := q.MaxConcurrent
				if maxQ > 0 && activeByQueue[qID] >= maxQ {
					continue
				}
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
			qID := cand.QueueID
			if qID == "" {
				qID = "main"
			}
			if q, ok := qMap[qID]; ok && q.MaxConcurrent > 0 && activeByQueue[qID] >= q.MaxConcurrent {
				continue
			}

			cand.Status = StatusActive
			cand.AttemptRoute = nil
			cand.ResumeCapability = engine.ResumeUnknown
			cand.SingleStream = false
			cand.NextRetryAt = 0
			cand.Error = ""
			cand.UpdatedAt = now.Unix()
			jobCopy := *cand

			runCtx, runCancel := context.WithCancel(m.ctx)
			ar := &activeRun{
				ctx:       runCtx,
				cancel:    runCancel,
				done:      make(chan struct{}),
				jobBucket: scheduler.NewTokenBucket(cand.SpeedLimitBps),
			}
			m.runs[cand.ID] = ar
			m.hadActiveRun = true
			activeCount++
			activeByQueue[qID]++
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
		_ = m.persistJob(item.job.ID)
		m.wg.Add(1)
		go m.executeJob(item.job, item.run)
	}

	if shouldTriggerPostAction {
		if postAction == ActionExitDaemon && m.onExitDaemon != nil {
			m.onExitDaemon()
			return
		}
		exec := m.powerExec
		exec.OptIn = exec.OptIn || allowPower
		_ = exec.Execute(postAction)
	}
}

func (m *Manager) hasQueuedLocked() bool {
	for _, j := range m.jobs {
		if j.Status == StatusQueued || j.Status == StatusWaitingNetwork {
			return true
		}
	}
	return false
}

func (m *Manager) executeJob(job *Job, ar *activeRun) {
	defer m.wg.Done()
	defer close(ar.done)

	specs, st, recipe, routing, decision, specErr := m.buildSpecsForJob(job)
	m.mu.Lock()
	if j := m.jobs[job.ID]; j != nil && m.runs[job.ID] == ar {
		// Persist only mode and reason. Proxy credentials and addresses stay out of telemetry.
		j.AttemptRoute = &dialer.AutoRoutingDecision{
			ConfiguredMode: decision.ConfiguredMode,
			EffectiveMode:  decision.EffectiveMode,
			Reason:         decision.Reason,
			ActiveNICCount: decision.ActiveNICCount,
		}
	}
	m.mu.Unlock()
	if specErr != nil {
		m.finishJobRun(job.ID, ar, nil, specErr)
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

	var hdrs map[string]string
	if job.HeadersEnc != "" {
		if dec, decErr := security.UnprotectHeaders(job.HeadersEnc); decErr == nil {
			hdrs = dec
		}
	}

	if job.MediaSpecJSON != "" {
		m.executeMediaJob(job, ar, specs, routing, budget, maxConns, hdrs)
		return
	}

	clientFn := m.routingClientFactory(routing, job.UseChromeTLS)
	var mon netif.Monitor
	if routing.Mode == dialer.RoutingDirectMultiNIC {
		mon = m.monitor
	}

	var lastPersist time.Time
	res, err := engine.Download(ar.ctx, engine.Config{
		JobID:                job.ID,
		URL:                  job.URL,
		Headers:              hdrs,
		OutputPath:           job.FinalPath,
		Interfaces:           specs,
		ExternalGlobalBucket: m.globalBucket,
		JobBucket:            ar.jobBucket,
		Budget:               budget,
		MaxConnsPerIface:     maxConns,
		ComputeSHA256:        true,
		UseChromeTLS:         job.UseChromeTLS,
		Routing:              routing,
		ClientFactory:        clientFn,
		Monitor:              mon,
		OnResumeCapability:   m.recordCapability(job.ID, ar),
		OnProgress: func(snap engine.ProgressSnapshot) {
			m.mu.Lock()
			j, ok := m.jobs[job.ID]
			if ok && j.Status == StatusActive {
				if snap.FinalPath != "" && j.FinalPath != snap.FinalPath {
					j.FinalPath = snap.FinalPath
					j.Filename = filepath.Base(snap.FinalPath)
				}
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
				j.Workers = snap.Workers
				j.BlockMap = snap.BlockMap
				j.UpdatedAt = time.Now().Unix()
				if time.Since(lastPersist) >= 2*time.Second {
					lastPersist = time.Now()
					_ = m.saveJobLocked(j.ID)
				}
			}
			m.mu.Unlock()
		},
	})

	m.finishJobRun(job.ID, ar, res, err)
}

func (m *Manager) recordCapability(id string, ar *activeRun) func(engine.ResumeCapability) {
	return func(capability engine.ResumeCapability) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if j := m.jobs[id]; j != nil && m.runs[id] == ar {
			j.ResumeCapability = capability
		}
	}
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
	j.Workers = nil
	j.UpdatedAt = now

	var completionAction, completedFinalPath string
	switch {
	case runErr == nil && res != nil:
		j.Status = StatusCompleted
		j.clearCompletedHeaders()
		j.FileID = res.FileID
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
		completionAction = j.CompletionAction
		completedFinalPath = j.FinalPath
		// Mark all XRay cells done on final completion.
		j.BlockMap = slices.Clone(j.BlockMap)
		for idx := range j.BlockMap {
			if j.BlockMap[idx].State == "pending" || j.BlockMap[idx].State == "active" {
				j.BlockMap[idx].State = "done"
			}
		}

	case errors.Is(runErr, engine.ErrLinkExpired):
		j.Status = StatusNeedsRefresh
		j.Error = runErr.Error()
		if off, sha, expSize, dlBytes, ok := captureJobSampleHash(j.ID, j.FinalPath, j.TotalSize); ok {
			if j.TotalSize <= 0 && expSize > 0 {
				j.TotalSize = expSize
			}
			if dlBytes > j.DownloadedBytes {
				j.DownloadedBytes = dlBytes
			}
			if j.SampleSHA256 == "" {
				j.SampleOffset = off
				j.SampleSHA256 = sha
			}
		}

	case errors.Is(runErr, context.Canceled) || reason == "cancel" || reason == "pause":
		if reason == "cancel" {
			j.Status = StatusCanceled
		} else {
			j.Status = StatusPaused
		}
		j.Error = ""

	case errors.Is(runErr, errAdaptersDisabled), errors.Is(runErr, engine.ErrAdapterCap):
		j.Status = StatusFailed
		j.Error = runErr.Error()

	case engine.IsTransientNetworkError(runErr):
		retry := m.retries[jobID]
		retry.delay = min(time.Minute, max(2*time.Second, 2*retry.delay))
		retry.due = m.nowFunc().Add(retry.delay)
		m.retries[jobID] = retry
		j.Status = StatusWaitingNetwork
		j.NextRetryAt = retry.due.Unix()
		j.Error = runErr.Error()
	default:
		if j.MaxRetries > 0 && j.RetryCount < j.MaxRetries {
			j.RetryCount++
			j.Status = StatusQueued
			j.Error = fmt.Sprintf("retrying (%d/%d): %v", j.RetryCount, j.MaxRetries, runErr)
		} else {
			j.Status = StatusFailed
			j.Error = runErr.Error()
		}
	}

	if j.Status != StatusWaitingNetwork {
		delete(m.retries, jobID)
		j.NextRetryAt = 0
	}
	completedCopy := *j
	shouldNotifyCompleted := j.Status == StatusCompleted
	_ = m.saveJobLocked(j.ID)
	m.mu.Unlock()

	if shouldNotifyCompleted {
		go func() {
			if err := storage.TouchDirChain(completedCopy.FinalPath, completedCopy.ManagedBase); err != nil {
				log.Printf("refresh folder dates for job %s: %v", completedCopy.ID, err)
			}
		}()
		m.onJobCompletedMuNotify(completedCopy)
	}
	if completionAction != "" && completionAction != "none" && completedFinalPath != "" {
		m.runCompletionAction(completionAction, completedFinalPath)
	}
}

func captureJobSampleHash(dlID, finalPath string, totalSize int64) (int64, string, int64, int64, bool) {
	if finalPath == "" {
		return 0, "", 0, 0, false
	}
	partPath, dbPath := storage.StagingPaths(finalPath, dlID)
	j, err := storage.OpenJournal(dbPath)
	if err != nil {
		return 0, "", 0, 0, false
	}
	if totalSize <= 0 {
		if rec, rErr := j.LoadDownload(dlID); rErr == nil && rec.ExpectedSize > 0 {
			totalSize = rec.ExpectedSize
		}
	}
	blocks, bErr := j.LoadCompletedBlocks(dlID)
	_ = j.Close()
	if bErr != nil || len(blocks) == 0 || totalSize <= 0 {
		return 0, "", totalSize, 0, false
	}
	var dlBytes int64
	for _, b := range blocks {
		dlBytes += b.Length
	}
	// Prefer block 0 when available; otherwise use the first verified block.
	off := blocks[0].Offset
	sha, ok := engine.ComputePartSampleHash(partPath, totalSize, off)
	return off, sha, totalSize, dlBytes, ok
}

func (m *Manager) currentRoutingConfig() dialer.RoutingConfig {
	return routingConfig(m.GetSettings())
}

func routingConfig(st Settings) dialer.RoutingConfig {
	var pw string
	if st.ProxyPasswordEnc != "" {
		if dec, err := security.UnprotectString(st.ProxyPasswordEnc); err == nil {
			pw = dec
		}
	}
	return dialer.RoutingConfig{
		Mode:          dialer.NormalizeRoutingMode(st.RoutingMode),
		ProxyURL:      strings.TrimSpace(st.ProxyURL),
		ProxyUsername: strings.TrimSpace(st.ProxyUsername),
		ProxyPassword: pw,
	}
}

func (m *Manager) routingClientFactory(routing dialer.RoutingConfig, useChromeTLS bool) engine.ClientFactory {
	if m.customClientFactory {
		return m.clientFactory
	}
	return func(ifc netif.Interface, timeout time.Duration) (*http.Client, error) {
		return dialer.NewRoutedDownloadHTTPClient(ifc, timeout, dialer.ClientOptions{
			UseChromeTLS: useChromeTLS,
			Routing:      routing,
		})
	}
}

func (m *Manager) resolveEffectiveRouting() (dialer.RoutingConfig, dialer.AutoRoutingDecision) {
	cfg, dec, _, _ := m.resolveRoutingSnapshot(m.GetSettings())
	return cfg, dec
}

func (m *Manager) resolveRoutingSnapshot(st Settings) (dialer.RoutingConfig, dialer.AutoRoutingDecision, []netif.Interface, error) {
	cfg := routingConfig(st)
	mode := cfg.Mode
	switch mode {
	case dialer.RoutingCustomProxy:
		return cfg, dialer.AutoRoutingDecision{
			ConfiguredMode: dialer.RoutingCustomProxy,
			EffectiveMode:  dialer.RoutingCustomProxy,
			Reason:         "custom_proxy",
		}, nil, nil
	case dialer.RoutingSystemVPN:
		return cfg, dialer.AutoRoutingDecision{
			ConfiguredMode: dialer.RoutingSystemVPN,
			EffectiveMode:  dialer.RoutingSystemVPN,
			Reason:         "manual_vpn",
			SystemProxyURL: dialer.SanitizedProxyDisplay(m.sysProxyFunc()),
		}, nil, nil
	case dialer.RoutingDirectMultiNIC:
		active, err := m.discoverFunc()
		return cfg, dialer.AutoRoutingDecision{
			ConfiguredMode: dialer.RoutingDirectMultiNIC,
			EffectiveMode:  dialer.RoutingDirectMultiNIC,
			Reason:         "manual_direct",
			ActiveNICCount: len(active),
		}, active, err
	default:
		all, _ := m.discoverAllFunc()
		active, err := m.discoverFunc()
		dec := dialer.ResolveAutoRouting(all, active, m.sysProxyFunc())
		resolvedCfg := cfg
		resolvedCfg.Mode = dec.EffectiveMode
		return resolvedCfg, dec, active, err
	}
}

// RoutedHTTPClient constructs an HTTP client honoring the live resolved routing mode
// (Smart Auto, Direct Multi-NIC, System VPN / OS Proxy, or Custom Proxy).
func (m *Manager) RoutedHTTPClient(timeout time.Duration) (*http.Client, error) {
	routing, dec := m.resolveEffectiveRouting()
	if m.customClientFactory {
		return m.clientFactory(dialer.VirtualRoutingInterfaceForDecision(routing, dec), timeout)
	}
	return dialer.NewRoutedHTTPClient(routing, timeout)
}

// RoutingStatus returns the live resolved routing mode, reason, and cached Exit IP.
func (m *Manager) RoutingStatus(_ context.Context) dialer.AutoRoutingDecision {
	_, dec := m.resolveEffectiveRouting()
	// Manual Direct ignores VPNs and proxies, but the UI still needs to know
	// about them to suggest switching when direct connections fail.
	if dec.ConfiguredMode == dialer.RoutingDirectMultiNIC {
		all, _ := m.discoverAllFunc()
		if vpn, ok := netif.DetectActiveVPNAdapter(all); ok {
			dec.VPNAdapterName = vpn.FriendlyName
		}
		dec.SystemProxyURL = dialer.SanitizedProxyDisplay(m.sysProxyFunc())
	}
	m.mu.Lock()
	for _, ov := range m.ifaceCache {
		if ov.PublicIP != "" {
			dec.ExitIP = ov.PublicIP
			break
		}
	}
	m.mu.Unlock()
	return dec
}

// TestRouting verifies outbound Exit Public IP & RTT for cfg (or active settings
// when cfg is nil) without leaking traffic over physical direct interfaces.
func (m *Manager) TestRouting(ctx context.Context, override *dialer.RoutingConfig) (dialer.ProbeResult, dialer.AutoRoutingDecision) {
	cfg := m.currentRoutingConfig()
	if override != nil {
		mode := dialer.NormalizeRoutingMode(override.Mode)
		cfg.Mode = mode
		if override.ProxyURL != "" || mode == dialer.RoutingCustomProxy {
			urlChanged := override.ProxyURL != "" && strings.TrimSpace(override.ProxyURL) != cfg.ProxyURL
			if urlChanged {
				cfg.ProxyPassword = ""
			}
			if override.ProxyURL != "" {
				cfg.ProxyURL = strings.TrimSpace(override.ProxyURL)
			}
			if override.ProxyUsername != "" {
				cfg.ProxyUsername = strings.TrimSpace(override.ProxyUsername)
			} else if urlChanged {
				cfg.ProxyUsername = ""
			}
			if override.ProxyPassword != "" {
				cfg.ProxyPassword = override.ProxyPassword
			}
		}
	}

	var dec dialer.AutoRoutingDecision
	switch dialer.NormalizeRoutingMode(cfg.Mode) {
	case dialer.RoutingAuto:
		all, _ := m.discoverAllFunc()
		active, _ := m.discoverFunc()
		dec = dialer.ResolveAutoRouting(all, active, m.sysProxyFunc())
		cfg.Mode = dec.EffectiveMode
	case dialer.RoutingDirectMultiNIC:
		active, _ := m.discoverFunc()
		dec = dialer.AutoRoutingDecision{ConfiguredMode: dialer.RoutingDirectMultiNIC, EffectiveMode: dialer.RoutingDirectMultiNIC, Reason: "manual_direct", ActiveNICCount: len(active)}
	case dialer.RoutingSystemVPN:
		dec = dialer.AutoRoutingDecision{ConfiguredMode: dialer.RoutingSystemVPN, EffectiveMode: dialer.RoutingSystemVPN, Reason: "manual_vpn", SystemProxyURL: dialer.SanitizedProxyDisplay(m.sysProxyFunc())}
	case dialer.RoutingCustomProxy:
		dec = dialer.AutoRoutingDecision{ConfiguredMode: dialer.RoutingCustomProxy, EffectiveMode: dialer.RoutingCustomProxy, Reason: "custom_proxy"}
	}

	if cfg.Mode == dialer.RoutingDirectMultiNIC {
		active, err := m.discoverFunc()
		if err != nil || len(active) == 0 {
			return dialer.ProbeResult{
				Interface: dialer.VirtualRoutingInterfaceForDecision(cfg, dec),
				Error:     "no active physical IPv4 interface available",
			}, dec
		}
		results := m.probeFunc(ctx, active[:1], 5*time.Second)
		if len(results) > 0 {
			dec.ExitIP = results[0].PublicIP
			return results[0], dec
		}
		return dialer.ProbeResult{Interface: active[0], Error: "probe returned no results"}, dec
	}
	res := dialer.ProbeRouting(ctx, cfg, 6*time.Second)
	dec.ExitIP = res.PublicIP
	return res, dec
}

// errAdaptersDisabled is a configuration problem, not an outage, so it must not
// match engine.IsTransientNetworkError and loop in waiting_network.
var errAdaptersDisabled = errors.New("all network adapters are turned off for downloads; turn one on in Network settings")

func (m *Manager) buildSpecsForJob(job *Job) ([]engine.InterfaceSpec, Settings, *Recipe, dialer.RoutingConfig, dialer.AutoRoutingDecision, error) {
	m.mu.Lock()
	st := m.settings
	m.mu.Unlock()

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

	routing, dec, active, err := m.resolveRoutingSnapshot(st)
	if routing.Mode != dialer.RoutingDirectMultiNIC && (dec.Reason != "single_nic_os_default" || err != nil || len(active) == 0) {
		virt := dialer.VirtualRoutingInterfaceForDecision(routing, dec)
		pref := st.InterfacePrefs[virt.StableID()]
		return []engine.InterfaceSpec{{
			Interface:            virt,
			CapBytes:             pref.CapBytes,
			RateLimitBytesPerSec: pref.RateLimitBps,
		}}, st, matchedRecipe, routing, dec, nil
	}

	if err != nil || len(active) == 0 {
		return nil, st, matchedRecipe, routing, dec, engine.ErrWaitingNetwork
	}

	// Under Auto with a sole adapter, traffic follows the OS default route
	// whatever the adapter's switch says, so honouring it would only strand jobs.
	soleAutoAdapter := dec.Reason == "single_nic_os_default" && len(active) == 1

	var specs []engine.InterfaceSpec
	for _, ifc := range active {
		id := ifc.StableID()
		pref, hasPref := st.InterfacePrefs[id]
		if hasPref && !pref.Enabled && !soleAutoAdapter {
			continue
		}
		specs = append(specs, engine.InterfaceSpec{
			Interface:            ifc,
			CapBytes:             pref.CapBytes,
			RateLimitBytesPerSec: pref.RateLimitBps,
		})
	}
	if len(specs) == 0 {
		return nil, st, matchedRecipe, routing, dec, errAdaptersDisabled
	}
	return specs, st, matchedRecipe, routing, dec, nil
}

// Preflight analyzes rawURL using the best active bound or routed HTTP client and
// returns ReliabilityReport plus auto-categorized destination metadata.
func (m *Manager) Preflight(ctx context.Context, rawURL string) (*engine.ReliabilityReport, string, error) {
	routing, dec := m.resolveEffectiveRouting()
	cf := m.routingClientFactory(routing, false)

	var client *http.Client
	if routing.Mode != dialer.RoutingDirectMultiNIC {
		c, cErr := cf(dialer.VirtualRoutingInterfaceForDecision(routing, dec), 12*time.Second)
		if cErr != nil {
			return nil, CategoryOther, fmt.Errorf("failed to initialize routed HTTP client: %w", cErr)
		}
		client = c
	} else {
		active, err := m.discoverFunc()
		if err != nil || len(active) == 0 {
			return nil, CategoryOther, fmt.Errorf("no active physical IPv4 interface available")
		}
		for _, ifc := range active {
			c, cErr := cf(ifc, 12*time.Second)
			if cErr == nil {
				client = c
				break
			}
		}
		if client == nil {
			return nil, CategoryOther, fmt.Errorf("failed to initialize HTTP client for preflight")
		}
	}
	defer client.CloseIdleConnections()

	ifaceCount := 1
	if routing.Mode == dialer.RoutingDirectMultiNIC {
		if active, err := m.discoverFunc(); err == nil && len(active) > 0 {
			ifaceCount = len(active)
		}
	}
	rep, err := engine.AnalyzeReliability(ctx, client, rawURL, ifaceCount)
	if err != nil {
		return nil, CategoryOther, err
	}
	cat := Categorize(rep.Filename, "")
	return rep, cat, nil
}

// AddJob persists and queues a new download job.
func (m *Manager) AddJob(req AddJobRequest) (Job, error) {
	job, err := m.prepareJob(req)
	if err != nil {
		return Job{}, err
	}
	return m.reserveAndSaveJob(job)
}

func (m *Manager) prepareJob(req AddJobRequest) (Job, error) {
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

	filename := storage.ResolveFilenameWithHint(req.URL, "", req.Filename)
	catRules, _ := m.store.LoadCategories()
	cat := req.Category
	var rememberedDir string
	if cat == "" {
		cat, rememberedDir = CategorizeWithRules(filename, req.URL, "", catRules)
	} else {
		for _, cr := range catRules {
			if strings.EqualFold(cr.Name, cat) && cr.RememberPath && strings.TrimSpace(cr.SaveDir) != "" {
				rememberedDir = strings.TrimSpace(cr.SaveDir)
				break
			}
		}
	}

	saveDir := strings.TrimSpace(req.SaveDir)
	if saveDir == "" && rememberedDir != "" {
		saveDir = rememberedDir
	}
	if saveDir == "" {
		saveDir = st.DownloadDir
		autoCat := st.AutoCategorize
		if recipe != nil && !recipe.Builtin {
			autoCat = recipe.AutoCategorize
		}
		if autoCat && cat != "" {
			saveDir = filepath.Join(saveDir, cat)
		}
	}
	if req.RememberCategoryPath && saveDir != "" && cat != "" {
		for _, cr := range catRules {
			if strings.EqualFold(cr.Name, cat) {
				cr.SaveDir = saveDir
				cr.RememberPath = true
				_ = m.store.SaveCategory(cr)
				break
			}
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

	var headersEnc string
	if len(req.Headers) > 0 {
		enc, encErr := security.ProtectHeaders(req.Headers)
		if encErr != nil {
			return Job{}, fmt.Errorf("encrypt request headers: %w", encErr)
		}
		headersEnc = enc
	}

	queueID := strings.TrimSpace(req.QueueID)
	if queueID == "" {
		queueID = "main"
	}
	maxRetries := req.MaxRetries
	if maxRetries == 0 {
		if qs, qErr := m.store.LoadQueues(); qErr == nil {
			for _, q := range qs {
				if q.ID == queueID {
					maxRetries = q.MaxRetries
					break
				}
			}
		}
	}

	now := time.Now().Unix()
	job := Job{
		ID:               newJobID(),
		URL:              strings.TrimSpace(req.URL),
		Filename:         filename,
		FinalPath:        finalPath,
		ManagedBase:      st.DownloadDir,
		ResumeCapability: engine.ResumeUnknown,
		Category:         cat,
		QueueID:          queueID,
		RecipeID:         req.RecipeID,
		Description:      strings.TrimSpace(req.Description),
		Status:           status,
		Priority:         req.Priority,
		TotalSize:        req.TotalSize,
		SpeedLimitBps:    req.SpeedLimitBps,
		CompletionAction: strings.TrimSpace(req.CompletionAction),
		MaxRetries:       maxRetries,
		ReliabilityScore: req.ReliabilityScore,
		ReliabilityGrade: req.ReliabilityGrade,
		BudgetMode:       budgetMode,
		MeteredCapBytes:  meteredCap,
		MaxConnsPerIface: maxConns,
		ScheduledOnly:    schedOnly,
		SourcePageURL:    strings.TrimSpace(req.SourcePageURL),
		HeadersEnc:       headersEnc,
		HasAuthHeaders:   security.HasAuthHeaders(req.Headers),
		UseChromeTLS:     req.UseChromeTLS,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	return job, nil
}

// LookupBrowserHandoff returns the durable SQLite handoff decision for requestID.
func (m *Manager) LookupBrowserHandoff(requestID string) (HandoffRecord, bool, error) {
	return m.store.GetBrowserHandoff(requestID)
}

// RecordRejectedBrowserHandoff atomically records a rejected browser handoff decision.
func (m *Manager) RecordRejectedBrowserHandoff(rec HandoffRecord) (HandoffRecord, bool, error) {
	return m.store.CommitBrowserHandoffRejected(rec)
}

// AcceptBrowserHandoffJob reserves a unique destination path and atomically commits
// both the new Job row and the accepted browser_handoffs record in one SQLite tx.
func (m *Manager) AcceptBrowserHandoffJob(
	requestID, payloadHash string,
	req AddJobRequest,
	buildResp func(Job) (string, error),
) (Job, HandoffRecord, bool, error) {
	job, err := m.prepareJob(req)
	if err != nil {
		return Job{}, HandoffRecord{}, false, err
	}

	m.persistMu.Lock()
	m.mu.Lock()
	job, err = m.reserveUniquePathLocked(job)
	m.mu.Unlock()
	if err != nil {
		m.persistMu.Unlock()
		return Job{}, HandoffRecord{}, false, err
	}

	respJSON := ""
	if buildResp != nil {
		respJSON, err = buildResp(job)
		if err != nil {
			m.persistMu.Unlock()
			return Job{}, HandoffRecord{}, false, err
		}
	}

	rec, replayed, cErr := m.store.CommitBrowserHandoffJob(HandoffRecord{
		RequestID:   requestID,
		PayloadHash: payloadHash,
		Response:    respJSON,
	}, job)
	if cErr != nil {
		m.persistMu.Unlock()
		return Job{}, rec, replayed, cErr
	}
	if !replayed {
		jCopy := job
		m.mu.Lock()
		m.jobs[job.ID] = &jCopy
		m.mu.Unlock()
	}
	m.persistMu.Unlock()

	if !replayed {
		m.tickSchedule()
	}
	return job, rec, replayed, nil
}

// AcceptBrowserHandoffPending atomically commits a DPAPI-encrypted pending confirmation
// and its accepted browser_handoffs record in one SQLite transaction, then kicks off
// asynchronous preflight enrichment without blocking the IPC ACK.
func (m *Manager) AcceptBrowserHandoffPending(
	requestID, payloadHash string,
	req AddJobRequest,
	buildResp func(PendingConfirmation) (string, error),
) (PendingConfirmation, HandoffRecord, bool, error) {
	pc := m.buildPendingConfirmation(req)

	raw, err := json.Marshal(pc)
	if err != nil {
		return PendingConfirmation{}, HandoffRecord{}, false, err
	}
	encrypted, err := security.ProtectString(string(raw))
	if err != nil {
		return PendingConfirmation{}, HandoffRecord{}, false, err
	}

	respJSON := ""
	if buildResp != nil {
		respJSON, err = buildResp(pc)
		if err != nil {
			return PendingConfirmation{}, HandoffRecord{}, false, err
		}
	}

	rec, replayed, cErr := m.store.CommitBrowserHandoffPending(HandoffRecord{
		RequestID:   requestID,
		PayloadHash: payloadHash,
		Response:    respJSON,
	}, pc.ID, encrypted)
	if cErr != nil {
		return PendingConfirmation{}, rec, replayed, cErr
	}
	if !replayed {
		m.pendingConfMu.Lock()
		m.pendingConfs[pc.ID] = pc
		m.pendingConfMu.Unlock()
		m.startPendingPreflight(pc.ID, req)
	}
	return pc, rec, replayed, nil
}

// Serialize persistence with inserts/deletes. Always take the latest snapshot
// after the preceding write so a delayed progress callback cannot revert a pause.
func (m *Manager) persistJob(id string) error {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return nil
	}
	snapshot := *j
	m.mu.Unlock()
	return m.store.SaveJob(snapshot)
}

// Called at the end of a mutation. Drops the queue lock for all SQLite I/O.
func (m *Manager) saveJobLocked(id string) error {
	m.mu.Unlock()
	defer m.mu.Lock()
	return m.persistJob(id)
}

func (m *Manager) reserveUniquePathLocked(job Job) (Job, error) {
	basePath := job.FinalPath
	ext := filepath.Ext(basePath)
	stem := strings.TrimSuffix(basePath, ext)
	for n := 0; ; n++ {
		candidate := basePath
		if n > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		occupied := false
		for _, existing := range m.jobs {
			if strings.EqualFold(filepath.Clean(existing.FinalPath), filepath.Clean(candidate)) {
				occupied = true
				break
			}
		}
		if _, err := os.Stat(storage.NormalizeLongPath(candidate)); err == nil {
			occupied = true
		} else if !os.IsNotExist(err) {
			return Job{}, err
		}
		if !occupied {
			job.FinalPath = candidate
			job.Filename = filepath.Base(candidate)
			break
		}
	}
	return job, nil
}

func (m *Manager) reserveAndSaveJob(job Job) (Job, error) {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	job, err := m.reserveUniquePathLocked(job)
	if err != nil {
		return Job{}, err
	}
	m.mu.Unlock()
	err = m.store.SaveJob(job)
	m.mu.Lock()
	if err != nil {
		return Job{}, err
	}
	jCopy := job
	m.jobs[job.ID] = &jCopy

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
	if j.Status == StatusQueued || j.Status == StatusWaitingNetwork {
		j.Status = StatusPaused
		j.UpdatedAt = time.Now().Unix()
		_ = m.saveJobLocked(j.ID)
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
	if j.Status == StatusCompleted || j.Status == StatusActive || j.Status == StatusMuxing {
		return nil
	}
	j.Status = StatusQueued
	j.Error = ""
	j.UpdatedAt = time.Now().Unix()
	return m.saveJobLocked(j.ID)
}

func (m *Manager) RetryJob(id string) error {
	return m.ResumeJob(id)
}

// RefreshJob validates newURL (+ optional fresh headers) against an existing
// job's expected size and 64 KiB sample-block SHA-256, then updates the URL
// and re-queues the job for seamless resume from its saved SQLite WAL blocks.
func (m *Manager) RefreshJob(ctx context.Context, id, newURL string, headers map[string]string) (Job, error) {
	newURL = strings.TrimSpace(newURL)
	if newURL == "" {
		return Job{}, fmt.Errorf("refresh URL is required")
	}

	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return Job{}, fmt.Errorf("job %q not found", id)
	}
	ar := m.runs[id]
	jobSnap := *j
	if ar != nil {
		ar.reason = "pause"
	}
	m.mu.Unlock()
	if ar != nil {
		ar.cancel()
		<-ar.done
		m.mu.Lock()
		if cur, exists := m.jobs[id]; exists {
			jobSnap = *cur
		}
		m.mu.Unlock()
	}

	// Ensure sample hash is captured if .nexora.part already has verified blocks.
	sampleOffset := jobSnap.SampleOffset
	sampleSHA := jobSnap.SampleSHA256
	expectedSize := jobSnap.TotalSize
	if sampleSHA == "" || expectedSize <= 0 {
		if off, sha, expSize, _, ok := captureJobSampleHash(jobSnap.ID, jobSnap.FinalPath, expectedSize); ok {
			if sampleSHA == "" {
				sampleOffset = off
				sampleSHA = sha
			}
			if expectedSize <= 0 && expSize > 0 {
				expectedSize = expSize
			}
		}
	}

	effectiveHeaders := headers
	if len(effectiveHeaders) == 0 && jobSnap.HeadersEnc != "" {
		if dec, decErr := security.UnprotectHeaders(jobSnap.HeadersEnc); decErr == nil {
			effectiveHeaders = security.ScopedHeaders(jobSnap.URL, newURL, dec)
		}
	}

	client, err := m.RoutedHTTPClient(12 * time.Second)
	if err != nil {
		return Job{}, err
	}
	defer client.CloseIdleConnections()

	pre, err := engine.VerifyRefreshedURL(ctx, client, newURL, effectiveHeaders, expectedSize, sampleOffset, sampleSHA)
	if err != nil {
		return Job{}, err
	}

	var nextHeadersEnc string
	hasAuth := false
	headers = effectiveHeaders
	if len(headers) > 0 {
		enc, encErr := security.ProtectHeaders(headers)
		if encErr != nil {
			return Job{}, fmt.Errorf("encrypt refreshed headers: %w", encErr)
		}
		nextHeadersEnc = enc
		hasAuth = security.HasAuthHeaders(headers)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok = m.jobs[id]
	if !ok {
		return Job{}, fmt.Errorf("job %q not found", id)
	}
	j.URL = newURL
	j.HeadersEnc = nextHeadersEnc
	j.HasAuthHeaders = hasAuth
	j.SampleOffset = sampleOffset
	j.SampleSHA256 = sampleSHA
	if j.TotalSize <= 0 && pre.TotalSize > 0 {
		j.TotalSize = pre.TotalSize
	}
	j.Status = StatusQueued
	j.Error = ""
	j.UpdatedAt = time.Now().Unix()

	if err := m.saveJobLocked(j.ID); err != nil {
		return Job{}, err
	}
	return *j, nil
}

// RecordDetectedMedia stores a redacted media stream entry from the browser.
func (m *Manager) RecordDetectedMedia(item DetectedMedia) {
	item.ID = newJobID()
	item.Headers = security.RedactHeaders(item.Headers)
	item.DetectedAt = time.Now().Unix()

	m.mu.Lock()
	defer m.mu.Unlock()
	// Deduplicate by URL, keeping most recent at front (max 50).
	filtered := make([]DetectedMedia, 0, len(m.media)+1)
	filtered = append(filtered, item)
	for _, existing := range m.media {
		if existing.URL != item.URL && len(filtered) < 50 {
			filtered = append(filtered, existing)
		}
	}
	m.media = filtered
}

// ListDetectedMedia returns recent redacted media stream detections.
func (m *Manager) ListDetectedMedia() []DetectedMedia {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]DetectedMedia, len(m.media))
	copy(out, m.media)
	return out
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
		_ = m.saveJobLocked(j.ID)
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) DeleteJob(id string, deleteFiles bool) error {
	if err := m.CancelJob(id); err != nil {
		return err
	}
	m.persistMu.Lock()
	defer m.persistMu.Unlock()

	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	if m.runs[id] != nil {
		m.mu.Unlock()
		return errors.New("job restarted while deleting")
	}
	snapshot := *j
	delete(m.jobs, id)
	delete(m.retries, id)
	m.mu.Unlock()
	restore := func(err error) error { m.mu.Lock(); m.jobs[id] = j; m.mu.Unlock(); return err }
	if deleteFiles && snapshot.FinalPath != "" {
		if snapshot.Status == StatusCompleted {
			if err := storage.RemoveOwned(snapshot.FinalPath, snapshot.FileID); err != nil {
				return restore(err)
			}
		}
		part, db := storage.StagingPaths(snapshot.FinalPath, id)
		// Never infer ownership of a partial from its name alone.
		if _, err := os.Stat(db); err == nil {
			journal, err := storage.OpenJournal(db)
			if err != nil {
				return restore(err)
			}
			rec, loadErr := journal.LoadDownload(id)
			partID, idErr := journal.PartIdentity(id)
			journal.Close()
			if idErr != nil {
				return restore(idErr)
			}
			if loadErr == nil && strings.EqualFold(rec.TempPath, part) {
				if err := storage.RemoveOwned(part, partID); err != nil {
					return restore(err)
				}
				if err := storage.RemoveSidecarFiles(db); err != nil {
					return restore(err)
				}
			}
		}
	}
	if err := m.store.DeleteJob(id); err != nil {
		return restore(err)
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
	return m.saveJobLocked(j.ID)
}

func (m *Manager) PauseAll() {
	m.mu.Lock()
	var ids []string
	for id, j := range m.jobs {
		if j.Status == StatusActive || j.Status == StatusQueued || j.Status == StatusWaitingNetwork {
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
		a, b := out[i], out[j]
		if (a.Status == StatusCompleted) != (b.Status == StatusCompleted) {
			return a.Status != StatusCompleted
		}
		if a.Status == StatusCompleted && a.CompletedAt != b.CompletedAt {
			return a.CompletedAt > b.CompletedAt
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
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
		next.MaxConnsPerIface = 16
	}
	if next.DownloadDir == "" {
		next.DownloadDir = m.GetSettings().DownloadDir
	}
	next.Polite = next.Polite.Normalize()
	next.Budget = next.Budget.Normalize()
	next.RoutingMode = dialer.NormalizeRoutingMode(next.RoutingMode)
	next.ProxyURL = strings.TrimSpace(next.ProxyURL)
	next.ProxyUsername = strings.TrimSpace(next.ProxyUsername)

	prev := m.GetSettings()
	if next.CaptureFileTypes == nil {
		next.CaptureFileTypes = prev.CaptureFileTypes
		if next.CaptureFileTypes == nil {
			next.CaptureFileTypes = DefaultCaptureFileTypes()
		}
	} else {
		next.CaptureFileTypes = NormalizeCaptureFileTypes(next.CaptureFileTypes)
	}
	if next.ExcludedSites == nil {
		next.ExcludedSites = prev.ExcludedSites
		if next.ExcludedSites == nil {
			next.ExcludedSites = DefaultExcludedSites()
		}
	} else {
		next.ExcludedSites = NormalizeExcludedSites(next.ExcludedSites)
	}
	if next.ProxyPassword != "" {
		enc, err := security.ProtectString(next.ProxyPassword)
		if err != nil {
			return Settings{}, fmt.Errorf("encrypt proxy password: %w", err)
		}
		next.ProxyPasswordEnc = enc
		next.ProxyPassword = ""
	} else if next.ProxyURL == "" {
		next.ProxyPasswordEnc = ""
	} else if next.ProxyPasswordEnc == "" {
		next.ProxyPasswordEnc = prev.ProxyPasswordEnc
	}
	next.HasProxyPassword = next.ProxyPasswordEnc != ""

	routingChanged := prev.RoutingMode != next.RoutingMode ||
		prev.ProxyURL != next.ProxyURL ||
		prev.ProxyUsername != next.ProxyUsername ||
		prev.ProxyPasswordEnc != next.ProxyPasswordEnc

	if err := m.store.SaveSettings(next); err != nil {
		return Settings{}, err
	}

	m.mu.Lock()
	m.settings = next
	if routingChanged {
		m.ifaceCache = nil
		m.lastProbeAt = time.Time{}
	}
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
	routing, dec := m.resolveEffectiveRouting()
	if routing.Mode != dialer.RoutingDirectMultiNIC && dec.Reason != "single_nic_os_default" {
		virt := dialer.VirtualRoutingInterfaceForDecision(routing, dec)
		id := virt.StableID()

		m.mu.Lock()
		st := m.settings
		needProbe := reprobe || len(m.ifaceCache) != 1 || m.ifaceCache[0].StableID != id || m.ifaceCache[0].Interface.FriendlyName != virt.FriendlyName || time.Since(m.lastProbeAt) > 60*time.Second
		var cached InterfaceOverview
		var hasCached bool
		if len(m.ifaceCache) == 1 && m.ifaceCache[0].StableID == id {
			cached = m.ifaceCache[0]
			hasCached = true
		}
		m.mu.Unlock()

		pref, ok := st.InterfacePrefs[id]
		if !ok {
			pref = InterfacePref{Enabled: true}
		}
		ov := InterfaceOverview{
			Interface: virt,
			StableID:  id,
			Pref:      pref,
		}
		if needProbe {
			pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			pr := dialer.ProbeRouting(pCtx, routing, 5*time.Second)
			cancel()
			ov.PublicIP = pr.PublicIP
			ov.RTTMs = pr.RTTMs
			ov.ProbeError = pr.Error
			m.mu.Lock()
			m.ifaceCache = []InterfaceOverview{ov}
			m.lastProbeAt = time.Now()
			m.mu.Unlock()
		} else if hasCached {
			ov.PublicIP = cached.PublicIP
			ov.RTTMs = cached.RTTMs
			ov.ProbeError = cached.ProbeError
		}
		return []InterfaceOverview{ov}, nil
	}

	active, err := m.discoverFunc()
	if err != nil {
		return nil, err
	}
	if len(active) == 0 && dec.Reason == "single_nic_os_default" {
		virt := dialer.VirtualRoutingInterfaceForDecision(routing, dec)
		id := virt.StableID()
		m.mu.Lock()
		needProbe := reprobe || len(m.ifaceCache) != 1 || m.ifaceCache[0].StableID != id || time.Since(m.lastProbeAt) > 60*time.Second
		var cached InterfaceOverview
		if len(m.ifaceCache) == 1 && m.ifaceCache[0].StableID == id {
			cached = m.ifaceCache[0]
		}
		m.mu.Unlock()
		ov := InterfaceOverview{Interface: virt, StableID: id, Pref: InterfacePref{Enabled: true}}
		if needProbe {
			pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			pr := dialer.ProbeRouting(pCtx, routing, 5*time.Second)
			cancel()
			ov.PublicIP = pr.PublicIP
			ov.RTTMs = pr.RTTMs
			ov.ProbeError = pr.Error
			m.mu.Lock()
			m.ifaceCache = []InterfaceOverview{ov}
			m.lastProbeAt = time.Now()
			m.mu.Unlock()
		} else {
			ov.PublicIP = cached.PublicIP
			ov.RTTMs = cached.RTTMs
			ov.ProbeError = cached.ProbeError
		}
		return []InterfaceOverview{ov}, nil
	}

	m.mu.Lock()
	st := m.settings
	cachedByID := make(map[string]InterfaceOverview, len(m.ifaceCache))
	for _, c := range m.ifaceCache {
		cachedByID[c.StableID] = c
	}
	missingCached := len(active) > 0 && len(m.ifaceCache) != len(active)
	for _, ifc := range active {
		if _, ok := cachedByID[ifc.StableID()]; !ok {
			missingCached = true
			break
		}
	}
	needProbe := reprobe || missingCached || len(m.ifaceCache) == 0 || time.Since(m.lastProbeAt) > 60*time.Second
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

// ProbeMedia inspects a media page URL, .m3u8 playlist, or .mpd manifest
// over an active bound interface without starting a download.
func (m *Manager) ProbeMedia(ctx context.Context, rawURL string, headers map[string]string, playlist bool) (*media.MediaInfo, error) {
	return m.ProbeMediaWithMime(ctx, rawURL, "", headers, playlist)
}

// ProbeMediaWithMime inspects rawURL using MIME type hints so extensionless
// HLS/DASH playlist URLs sniffed by the browser route natively to Nexora's
// segmented media engine without requiring yt-dlp.
func (m *Manager) ProbeMediaWithMime(ctx context.Context, rawURL, mimeType string, headers map[string]string, playlist bool) (*media.MediaInfo, error) {
	routing, dec := m.resolveEffectiveRouting()
	cf := m.routingClientFactory(routing, false)
	var client *http.Client
	if routing.Mode != dialer.RoutingDirectMultiNIC {
		c, cErr := cf(dialer.VirtualRoutingInterfaceForDecision(routing, dec), 15*time.Second)
		if cErr != nil {
			return nil, fmt.Errorf("failed to initialize routed HTTP client for media probe: %w", cErr)
		}
		client = c
	} else {
		active, err := m.discoverFunc()
		if err != nil || len(active) == 0 {
			return nil, fmt.Errorf("no active physical IPv4 interface available")
		}
		for _, ifc := range active {
			c, cErr := cf(ifc, 15*time.Second)
			if cErr == nil {
				client = c
				break
			}
		}
		if client == nil {
			return nil, fmt.Errorf("failed to initialize HTTP client for media probe")
		}
	}
	defer client.CloseIdleConnections()

	cleanURL := strings.TrimSpace(rawURL)
	lowerPath := strings.ToLower(strings.Split(cleanURL, "?")[0])
	ct := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))

	isHLSMime := ct == "application/vnd.apple.mpegurl" || ct == "application/x-mpegurl" || ct == "audio/mpegurl" || ct == "audio/x-mpegurl"
	if isHLSMime && !strings.HasSuffix(lowerPath, ".m3u8") {
		pl, err := media.FetchHLSPlaylist(ctx, client, cleanURL, headers)
		if err != nil {
			return nil, err
		}
		title := strings.TrimSuffix(storage.ResolveFilename(cleanURL, ""), ".m3u8")
		if title == "" {
			title = "hls-stream"
		}
		info := &media.MediaInfo{
			Title:          title,
			Extractor:      "nexora-hls",
			WebpageURL:     cleanURL,
			DirectKind:     "hls",
			Duration:       pl.TotalDuration,
			DefaultHeaders: headers,
		}
		if pl.IsMaster && len(pl.Variants) > 0 {
			for i, v := range pl.Variants {
				info.Formats = append(info.Formats, media.MediaFormat{
					FormatID:    fmt.Sprintf("hls-v%d", i),
					Ext:         "mp4",
					URL:         v.URL,
					Protocol:    "m3u8_native",
					Width:       v.Width,
					Height:      v.Height,
					TBRKbps:     float64(v.Bandwidth) / 1000.0,
					HasVideo:    true,
					HasAudio:    v.AudioGroup == "",
					Label:       fmt.Sprintf("%dp (HLS)", v.Height),
					HTTPHeaders: headers,
				})
			}
		} else {
			info.Formats = []media.MediaFormat{{
				FormatID:    "hls-0",
				Ext:         "mp4",
				URL:         cleanURL,
				Protocol:    "m3u8_native",
				HasVideo:    true,
				HasAudio:    true,
				Label:       fmt.Sprintf("HLS VOD (%d segments)", len(pl.Segments)),
				HTTPHeaders: headers,
			}}
		}
		return info, nil
	}

	if ct == "application/dash+xml" && !strings.HasSuffix(lowerPath, ".mpd") {
		mpd, err := media.FetchDASHManifest(ctx, client, cleanURL, headers)
		if err != nil {
			return nil, err
		}
		title := strings.TrimSuffix(storage.ResolveFilename(cleanURL, ""), ".mpd")
		if title == "" {
			title = "dash-stream"
		}
		info := &media.MediaInfo{
			Title:          title,
			Extractor:      "nexora-dash",
			WebpageURL:     cleanURL,
			DirectKind:     "dash",
			Duration:       mpd.DurationSec,
			DefaultHeaders: headers,
		}
		for _, rep := range mpd.Representations {
			info.Formats = append(info.Formats, media.MediaFormat{
				FormatID:    rep.ID,
				Ext:         rep.Ext,
				URL:         cleanURL,
				Protocol:    "http_dash_segments",
				Width:       rep.Width,
				Height:      rep.Height,
				FPS:         rep.FPS,
				VideoCodec:  rep.Codecs,
				TBRKbps:     float64(rep.Bandwidth) / 1000.0,
				HasVideo:    rep.Kind == "video",
				HasAudio:    rep.Kind == "audio",
				Label:       fmt.Sprintf("%s (%s)", rep.Kind, rep.Ext),
				HTTPHeaders: headers,
			})
		}
		return info, nil
	}

	return media.ProbeMedia(ctx, client, rawURL, headers, media.ProbeOptions{
		PlaylistMode: playlist,
		ProxyURL:     dialer.EffectiveProxyURLForExternalTools(routing),
	})
}

// AddMediaJob probes req.URL, selects matching video/audio/subtitle streams,
// encrypts cookies/headers via DPAPI, and queues a persistent multi-interface media job.
func (m *Manager) AddMediaJob(ctx context.Context, req AddMediaJobRequest) (Job, error) {
	if strings.TrimSpace(req.URL) == "" {
		return Job{}, fmt.Errorf("media url is required")
	}

	info, err := m.ProbeMediaWithMime(ctx, req.URL, req.MimeType, req.Headers, req.PlaylistMode)
	if err != nil {
		return Job{}, err
	}

	vid, aud, err := media.SelectFormats(info, req.Quality, req.VideoFormatID, req.AudioFormatID)
	if err != nil {
		return Job{}, err
	}

	preset := media.ConvertPreset(strings.ToLower(strings.TrimSpace(req.ConvertPreset)))
	if preset == "" {
		preset = media.PresetOriginal
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(info.Title)
	}
	if title == "" {
		title = "nexora-media"
	}

	ext := ".mp4"
	cat := CategoryVideos
	switch preset {
	case media.PresetMP3:
		ext = ".mp3"
		cat = CategoryMusic
	case media.PresetM4A:
		ext = ".m4a"
		cat = CategoryMusic
	case media.PresetMP4:
		ext = ".mp4"
	default:
		if vid == nil && aud != nil {
			cat = CategoryMusic
			if aud.Ext != "" {
				ext = "." + strings.TrimPrefix(aud.Ext, ".")
			} else {
				ext = ".m4a"
			}
		} else if vid != nil && aud == nil && vid.Ext != "" {
			ext = "." + strings.TrimPrefix(vid.Ext, ".")
		}
	}

	filename := storage.SanitizeFilename(title)
	if !strings.HasSuffix(strings.ToLower(filename), strings.ToLower(ext)) {
		filename += ext
	}

	m.mu.Lock()
	st := m.settings
	m.mu.Unlock()

	var recipe *Recipe
	if req.RecipeID != "" {
		if recs, rErr := m.store.LoadRecipes(); rErr == nil {
			for i := range recs {
				if recs[i].ID == req.RecipeID {
					r := recs[i]
					recipe = &r
					break
				}
			}
		}
	}

	saveDir := strings.TrimSpace(req.SaveDir)
	if saveDir == "" {
		saveDir = st.DownloadDir
		autoCat := st.AutoCategorize
		if recipe != nil && !recipe.Builtin {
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

	spec := MediaJobSpec{
		SourceURL:     strings.TrimSpace(req.URL),
		Title:         title,
		Kind:          info.DirectKind,
		Quality:       req.Quality,
		VideoFormat:   vid,
		AudioFormat:   aud,
		ConvertPreset: string(preset),
		DurationSec:   info.Duration,
	}
	if req.SubtitleLang != "" {
		for _, sub := range info.Subtitles {
			if strings.EqualFold(sub.Lang, req.SubtitleLang) {
				spec.SubtitleURL = sub.URL
				spec.SubtitleLang = sub.Lang
				spec.SubtitleExt = sub.Ext
				break
			}
		}
	}
	specBytes, err := sealMediaPlan(spec)
	if err != nil {
		return Job{}, err
	}

	mergedHeaders := make(map[string]string)
	for k, v := range info.DefaultHeaders {
		mergedHeaders[k] = v
	}
	if vid != nil {
		for k, v := range vid.HTTPHeaders {
			mergedHeaders[k] = v
		}
	}
	if aud != nil {
		for k, v := range aud.HTTPHeaders {
			if _, exists := mergedHeaders[k]; !exists {
				mergedHeaders[k] = v
			}
		}
	}
	for k, v := range req.Headers {
		mergedHeaders[k] = v
	}

	var headersEnc string
	if len(mergedHeaders) > 0 {
		enc, encErr := security.ProtectHeaders(mergedHeaders)
		if encErr != nil {
			return Job{}, fmt.Errorf("encrypt media headers: %w", encErr)
		}
		headersEnc = enc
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

	now := time.Now().Unix()
	job := Job{
		ID:               newJobID(),
		URL:              strings.TrimSpace(req.URL),
		Filename:         filename,
		FinalPath:        finalPath,
		ManagedBase:      st.DownloadDir,
		ResumeCapability: engine.ResumeUnknown,
		Category:         cat,
		RecipeID:         req.RecipeID,
		Status:           StatusQueued,
		BudgetMode:       budgetMode,
		MeteredCapBytes:  meteredCap,
		MaxConnsPerIface: maxConns,
		ScheduledOnly:    schedOnly,
		SourcePageURL:    strings.TrimSpace(req.URL),
		HeadersEnc:       headersEnc,
		HasAuthHeaders:   security.HasAuthHeaders(mergedHeaders),
		MediaKind:        info.DirectKind,
		ConvertPreset:    string(preset),
		UseChromeTLS:     req.UseChromeTLS,
		MediaSpecJSON:    specBytes,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	job, err = m.reserveAndSaveJob(job)
	if err != nil {
		return Job{}, err
	}
	m.tickSchedule()
	return job, nil
}

func sealMediaPlan(spec MediaJobSpec) (string, error) {
	strip := func(f *media.MediaFormat) *media.MediaFormat {
		if f == nil {
			return nil
		}
		copy := *f
		copy.HTTPHeaders = nil
		return &copy
	}
	spec.VideoFormat = strip(spec.VideoFormat)
	spec.AudioFormat = strip(spec.AudioFormat)
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	enc, err := security.ProtectString(string(raw))
	if err != nil {
		return "", err
	}
	return "dpapi:" + enc, nil
}

func (m *Manager) executeMediaJob(
	job *Job,
	ar *activeRun,
	specs []engine.InterfaceSpec,
	routing dialer.RoutingConfig,
	budget scheduler.BoostBudgetPolicy,
	maxConns int,
	hdrs map[string]string,
) {
	var spec MediaJobSpec
	plan := job.MediaSpecJSON
	if strings.HasPrefix(plan, "dpapi:") {
		plain, err := security.UnprotectString(strings.TrimPrefix(plan, "dpapi:"))
		if err != nil {
			m.finishJobRun(job.ID, ar, nil, err)
			return
		}
		plan = plain
	}
	if err := json.Unmarshal([]byte(plan), &spec); err != nil {
		m.finishJobRun(job.ID, ar, nil, fmt.Errorf("invalid media spec: %w", err))
		return
	}

	var lastPersist time.Time
	emitProg := func(snap engine.ProgressSnapshot) {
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
			j.Interfaces = snap.Interfaces
			j.BlockMap = snap.BlockMap
			j.UpdatedAt = time.Now().Unix()
			if time.Since(lastPersist) >= 2*time.Second {
				lastPersist = time.Now()
				_ = m.saveJobLocked(j.ID)
			}
		}
		m.mu.Unlock()
	}

	cf := m.routingClientFactory(routing, job.UseChromeTLS)
	var mon netif.Monitor
	if routing.Mode == dialer.RoutingDirectMultiNIC {
		mon = m.monitor
	}

	runMediaTrack := func(trackID, trackURL, protocol, outTarget string) (*engine.Result, error) {
		trackHdrs := security.ScopedHeaders(job.URL, trackURL, hdrs)
		if protocol == "m3u8_native" || strings.HasSuffix(strings.ToLower(strings.Split(trackURL, "?")[0]), ".m3u8") {
			client, cErr := cf(specs[0].Interface, 15*time.Second)
			if cErr != nil {
				return nil, cErr
			}
			pl, pErr := media.FetchHLSPlaylist(ar.ctx, client, trackURL, trackHdrs)
			client.CloseIdleConnections()
			if pErr != nil {
				return nil, pErr
			}
			if pl.IsMaster && len(pl.Variants) > 0 {
				client2, c2Err := cf(specs[0].Interface, 15*time.Second)
				if c2Err != nil {
					return nil, c2Err
				}
				pl, pErr = media.FetchHLSPlaylist(ar.ctx, client2, pl.Variants[0].URL, security.ScopedHeaders(trackURL, pl.Variants[0].URL, trackHdrs))
				client2.CloseIdleConnections()
				if pErr != nil {
					return nil, pErr
				}
			}
			sRes, sErr := media.RunSegmentedDownload(ar.ctx, media.SegmentRunConfig{
				OriginURL:            trackURL,
				JobID:                trackID,
				Title:                spec.Title,
				OutputPath:           outTarget,
				InitSegment:          pl.InitSegment,
				Segments:             pl.Segments,
				Headers:              trackHdrs,
				Interfaces:           specs,
				ExternalGlobalBucket: m.globalBucket,
				Budget:               budget,
				MaxConnsPerIface:     maxConns,
				UseChromeTLS:         job.UseChromeTLS,
				Routing:              routing,
				ClientFactory:        cf,
				OnProgress:           emitProg,
			})
			if sErr != nil {
				return nil, sErr
			}
			return &engine.Result{TotalSize: sRes.TotalBytes, DownloadedBytes: sRes.TotalBytes, ResumedBytes: sRes.ResumedBytes, FinalPath: sRes.FinalPath, FileID: sRes.FileID}, nil
		}

		if protocol == "http_dash_segments" || strings.HasSuffix(strings.ToLower(strings.Split(trackURL, "?")[0]), ".mpd") {
			client, cErr := cf(specs[0].Interface, 15*time.Second)
			if cErr != nil {
				return nil, cErr
			}
			mpd, dErr := media.FetchDASHManifest(ar.ctx, client, trackURL, trackHdrs)
			client.CloseIdleConnections()
			if dErr != nil {
				return nil, dErr
			}
			var rep *media.DASHRepresentation
			for i := range mpd.Representations {
				if (spec.VideoFormat != nil && mpd.Representations[i].ID == spec.VideoFormat.FormatID) ||
					(spec.AudioFormat != nil && mpd.Representations[i].ID == spec.AudioFormat.FormatID) {
					rep = &mpd.Representations[i]
					break
				}
			}
			if rep == nil {
				rep = &mpd.Representations[0]
			}
			sRes, sErr := media.RunSegmentedDownload(ar.ctx, media.SegmentRunConfig{
				OriginURL:            trackURL,
				JobID:                trackID,
				Title:                spec.Title,
				OutputPath:           outTarget,
				InitSegment:          rep.InitSegment,
				Segments:             rep.Segments,
				Headers:              trackHdrs,
				Interfaces:           specs,
				ExternalGlobalBucket: m.globalBucket,
				Budget:               budget,
				MaxConnsPerIface:     maxConns,
				UseChromeTLS:         job.UseChromeTLS,
				Routing:              routing,
				ClientFactory:        cf,
				OnProgress:           emitProg,
			})
			if sErr != nil {
				return nil, sErr
			}
			return &engine.Result{TotalSize: sRes.TotalBytes, DownloadedBytes: sRes.TotalBytes, ResumedBytes: sRes.ResumedBytes, FinalPath: sRes.FinalPath, FileID: sRes.FileID}, nil
		}

		dRes, dErr := engine.Download(ar.ctx, engine.Config{
			JobID:                trackID,
			URL:                  trackURL,
			Headers:              trackHdrs,
			OutputPath:           outTarget,
			Interfaces:           specs,
			ExternalGlobalBucket: m.globalBucket,
			Budget:               budget,
			MaxConnsPerIface:     maxConns,
			UseChromeTLS:         job.UseChromeTLS,
			Routing:              routing,
			ClientFactory:        cf,
			Monitor:              mon,
			OnResumeCapability:   m.recordCapability(job.ID, ar),
			OnProgress:           emitProg,
		})
		if dErr != nil {
			return nil, dErr
		}
		return dRes, nil
	}

	preset := media.ConvertPreset(spec.ConvertPreset)
	if preset == "" {
		preset = media.PresetOriginal
	}
	needsMux := (spec.VideoFormat != nil && spec.AudioFormat != nil) || preset != media.PresetOriginal || spec.SubtitleURL != ""

	var (
		videoPath, audioPath, subPath string
		totalDL, totalResumed         int64
	)

	if !needsMux {
		// Single stream without FFmpeg transcode/remux -> download straight to FinalPath.
		fmtObj := spec.VideoFormat
		if fmtObj == nil {
			fmtObj = spec.AudioFormat
		}
		if fmtObj == nil {
			m.finishJobRun(job.ID, ar, nil, fmt.Errorf("no selected format in media spec"))
			return
		}
		result, err := runMediaTrack(job.ID, fmtObj.URL, fmtObj.Protocol, job.FinalPath)
		if err == nil {
			result.SHA256, _ = sha256File(result.FinalPath)
		}
		m.finishJobRun(job.ID, ar, result, err)
		return
	}

	ffmpegPath, _, hasFFmpeg := media.ResolveTool("ffmpeg")
	if !hasFFmpeg {
		m.finishJobRun(job.ID, ar, nil, fmt.Errorf("%w: ffmpeg required to remux/convert (%s)", media.ErrToolNotFound, media.WingetInstallHint))
		return
	}

	stage, release, err := media.OpenStage(filepath.Dir(job.FinalPath), "mux:"+job.ID)
	if err != nil {
		m.finishJobRun(job.ID, ar, nil, err)
		return
	}
	published := false
	defer func() { release(published) }()
	if spec.VideoFormat != nil {
		videoPath = filepath.Join(stage, "video.tmp")
		track, err := runMediaTrack(job.ID+"-v", spec.VideoFormat.URL, spec.VideoFormat.Protocol, videoPath)
		if err != nil {
			m.finishJobRun(job.ID, ar, nil, err)
			return
		}
		videoPath = track.FinalPath
		totalDL += track.DownloadedBytes
		totalResumed += track.ResumedBytes
	}
	if spec.AudioFormat != nil {
		audioPath = filepath.Join(stage, "audio.tmp")
		track, err := runMediaTrack(job.ID+"-a", spec.AudioFormat.URL, spec.AudioFormat.Protocol, audioPath)
		if err != nil {
			m.finishJobRun(job.ID, ar, nil, err)
			return
		}
		audioPath = track.FinalPath
		totalDL += track.DownloadedBytes
		totalResumed += track.ResumedBytes
	}
	if spec.SubtitleURL != "" {
		subExt := spec.SubtitleExt
		if subExt == "" {
			subExt = "vtt"
		}
		target := filepath.Join(stage, storage.SanitizeFilename("subtitle."+subExt))
		if track, sErr := runMediaTrack(job.ID+"-s", spec.SubtitleURL, "https", target); sErr == nil {
			subPath = track.FinalPath
		}
	}

	m.mu.Lock()
	if j, ok := m.jobs[job.ID]; ok {
		j.Status = StatusMuxing
		j.SpeedBps = 0
		j.MuxProgress = 0
		_ = m.saveJobLocked(j.ID)
	}
	m.mu.Unlock()

	var subs []media.SubtitleInput
	if subPath != "" {
		subs = append(subs, media.SubtitleInput{Lang: spec.SubtitleLang, Path: subPath})
	}

	muxTmpOut := filepath.Join(stage, "mux.tmp"+filepath.Ext(job.FinalPath))
	err = media.RemuxOrConvert(ar.ctx, media.FFmpegOptions{
		FFmpegPath:       ffmpegPath,
		VideoInput:       videoPath,
		AudioInput:       audioPath,
		Subtitles:        subs,
		OutputPath:       muxTmpOut,
		Preset:           preset,
		TotalDurationSec: spec.DurationSec,
		OnProgress: func(pct float64) {
			m.mu.Lock()
			if j, ok := m.jobs[job.ID]; ok {
				j.MuxProgress = pct
			}
			m.mu.Unlock()
		},
	})
	if err != nil {
		_ = os.Remove(muxTmpOut)
		m.finishJobRun(job.ID, ar, nil, err)
		return
	}

	finalPath, fileID, err := storage.FinalizeUnique(muxTmpOut, job.FinalPath)
	if err != nil {
		m.finishJobRun(job.ID, ar, nil, err)
		return
	}
	published = true
	finalStat, _ := os.Stat(finalPath)
	finalSize := totalDL
	if finalStat != nil {
		finalSize = finalStat.Size()
	}
	sum, _ := sha256File(finalPath)
	m.finishJobRun(job.ID, ar, &engine.Result{
		FinalPath: finalPath, FileID: fileID,
		TotalSize:       finalSize,
		DownloadedBytes: totalDL,
		ResumedBytes:    totalResumed,
		SHA256:          sum,
	}, nil)
}

func sha256File(path string) (string, error) {
	f, err := os.Open(storage.NormalizeLongPath(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// UpdateJobOptions updates live per-job speed caps, queue membership, description,
// category, or completion action without pausing active downloads.
func (m *Manager) UpdateJobOptions(id string, patch JobOptionsPatch) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, fmt.Errorf("job %q not found", id)
	}
	if patch.SpeedLimitBps != nil {
		bps := *patch.SpeedLimitBps
		if bps < 0 {
			bps = 0
		}
		j.SpeedLimitBps = bps
		if ar, running := m.runs[id]; running && ar.jobBucket != nil {
			ar.jobBucket.SetRate(bps)
		}
	}
	if patch.CompletionAction != nil {
		j.CompletionAction = strings.TrimSpace(*patch.CompletionAction)
	}
	if patch.QueueID != nil && strings.TrimSpace(*patch.QueueID) != "" {
		j.QueueID = strings.TrimSpace(*patch.QueueID)
	}
	if patch.Description != nil {
		j.Description = strings.TrimSpace(*patch.Description)
	}
	if patch.Category != nil && strings.TrimSpace(*patch.Category) != "" {
		j.Category = strings.TrimSpace(*patch.Category)
	}
	if patch.MaxRetries != nil && *patch.MaxRetries >= 0 {
		j.MaxRetries = *patch.MaxRetries
	}
	j.UpdatedAt = time.Now().Unix()
	if err := m.saveJobLocked(j.ID); err != nil {
		return Job{}, err
	}
	return *j, nil
}

func (m *Manager) SetOnJobCompleted(fn func(Job)) {
	m.mu.Lock()
	m.onJobCompleted = fn
	m.mu.Unlock()
}

func (m *Manager) onJobCompletedMuNotify(job Job) {
	m.mu.Lock()
	fn := m.onJobCompleted
	m.mu.Unlock()
	if fn != nil {
		go fn(job)
	}
}

func (m *Manager) runCompletionAction(action, finalPath string) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "", "none", "notify", "show_complete":
		return
	case "open_file":
		if err := m.invokeOpenPath("file", finalPath); err != nil {
			log.Printf("completion action: %v", err)
		}
	case "open_folder":
		if err := m.invokeOpenPath("folder", finalPath); err != nil {
			log.Printf("completion action: %v", err)
		}
	case "sleep":
		st := m.GetSettings()
		exec := m.powerExec
		exec.OptIn = exec.OptIn || st.AllowPowerActions
		_ = exec.Execute(ActionSleep)
	case "shutdown":
		st := m.GetSettings()
		exec := m.powerExec
		exec.OptIn = exec.OptIn || st.AllowPowerActions
		_ = exec.Execute(ActionShutdown)
	}
}

func (m *Manager) invokeOpenPath(mode, targetPath string) error {
	if m.openPathFunc != nil {
		return m.openPathFunc(mode, targetPath)
	}
	if mode == "folder" {
		return winshell.ShowInFolder(targetPath)
	}
	return winshell.Open(targetPath)
}

// OpenJobFolder opens the containing folder (highlighting final_path on Windows).
func (m *Manager) OpenJobFolder(id string) error {
	j, ok := m.GetJob(id)
	if !ok {
		return fmt.Errorf("job %q not found", id)
	}
	if j.FinalPath == "" {
		return fmt.Errorf("job %q has no file path", id)
	}
	return m.invokeOpenPath("folder", j.FinalPath)
}

func (m *Manager) ListCategories() ([]CategoryRule, error) {
	return m.store.LoadCategories()
}

func (m *Manager) SaveCategory(c CategoryRule) (CategoryRule, error) {
	if strings.TrimSpace(c.Name) == "" {
		return CategoryRule{}, fmt.Errorf("category name is required")
	}
	if strings.TrimSpace(c.ID) == "" {
		c.ID = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(c.Name), " ", "-"))
	}
	if err := m.store.SaveCategory(c); err != nil {
		return CategoryRule{}, err
	}
	return c, nil
}

func (m *Manager) DeleteCategory(id string) error {
	return m.store.DeleteCategory(id)
}

func (m *Manager) ListQueues() ([]DownloadQueue, error) {
	return m.store.LoadQueues()
}

func (m *Manager) SaveQueue(q DownloadQueue) (DownloadQueue, error) {
	if strings.TrimSpace(q.Name) == "" {
		return DownloadQueue{}, fmt.Errorf("queue name is required")
	}
	if strings.TrimSpace(q.ID) == "" {
		q.ID = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(q.Name), " ", "-"))
	}
	if q.MaxConcurrent <= 0 {
		q.MaxConcurrent = 2
	}
	if err := m.store.SaveQueue(q); err != nil {
		return DownloadQueue{}, err
	}
	return q, nil
}

func (m *Manager) DeleteQueue(id string) error {
	return m.store.DeleteQueue(id)
}

// ReorderQueueJobs assigns descending priorities to jobIDs within queueID.
func (m *Manager) ReorderQueueJobs(queueID string, jobIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	base := len(jobIDs) * 10
	for idx, id := range jobIDs {
		j, ok := m.jobs[id]
		if !ok {
			continue
		}
		if queueID != "" {
			j.QueueID = queueID
		}
		j.Priority = base - idx*10
		j.UpdatedAt = time.Now().Unix()
		if err := m.saveJobLocked(j.ID); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) buildPendingConfirmation(req AddJobRequest) PendingConfirmation {
	filename := storage.ResolveFilenameWithHint(req.URL, "", req.Filename)
	rules, _ := m.store.LoadCategories()
	cat, _ := CategorizeWithRules(filename, req.URL, "", rules)

	return PendingConfirmation{
		ID:               "pend-" + newJobID(),
		Request:          req,
		SuggestedName:    filename,
		SuggestedCat:     cat,
		EstimatedSize:    req.TotalSize,
		ReliabilityScore: req.ReliabilityScore,
		ReliabilityGrade: req.ReliabilityGrade,
		CreatedAt:        time.Now().Unix(),
	}
}

func (m *Manager) startPendingPreflight(pendingID string, origReq AddJobRequest) {
	go func() {
		pCtx, cancel := context.WithTimeout(m.ctx, 2500*time.Millisecond)
		defer cancel()
		rep, cat, err := m.Preflight(pCtx, origReq.URL)
		if err != nil || rep == nil {
			return
		}
		m.pendingConfMu.Lock()
		defer m.pendingConfMu.Unlock()
		cur, exists := m.pendingConfs[pendingID]
		if !exists {
			return
		}
		if rep.TotalSize > 0 {
			cur.EstimatedSize = rep.TotalSize
		}
		if rep.Filename != "" && !storage.LooksLikeOpaqueFilename(rep.Filename) &&
			(cur.SuggestedName == "" || storage.LooksLikeOpaqueFilename(cur.SuggestedName)) {
			cur.SuggestedName = rep.Filename
			if cat != "" {
				cur.SuggestedCat = cat
			}
		}
		if (cur.SuggestedCat == "" || cur.SuggestedCat == CategoryOther) && cat != "" {
			cur.SuggestedCat = cat
		}
		if rep.Score > 0 {
			cur.ReliabilityScore = rep.Score
			cur.ReliabilityGrade = rep.Grade
		}
		m.pendingConfs[pendingID] = cur
	}()
}

// QueuePendingConfirmation parks a browser-intercepted download until the user
// confirms it in the IDM-style Download File Info modal.
func (m *Manager) QueuePendingConfirmation(req AddJobRequest) PendingConfirmation {
	pc := m.buildPendingConfirmation(req)
	m.pendingConfMu.Lock()
	m.pendingConfs[pc.ID] = pc
	m.pendingConfMu.Unlock()
	m.startPendingPreflight(pc.ID, req)
	return pc
}

// QueuePendingConfirmationDurable encrypts the request before acknowledging it.
func (m *Manager) QueuePendingConfirmationDurable(req AddJobRequest) (PendingConfirmation, error) {
	pc := m.QueuePendingConfirmation(req)
	raw, err := json.Marshal(pc)
	if err == nil {
		var encrypted string
		encrypted, err = security.ProtectString(string(raw))
		if err == nil {
			err = m.store.SaveBrowserPending(pc.ID, encrypted)
		}
	}
	if err != nil {
		m.DismissPendingDownload(pc.ID)
		return PendingConfirmation{}, err
	}
	return pc, nil
}

func (m *Manager) GetPendingConfirmation(id string) (PendingConfirmation, bool) {
	m.pendingConfMu.Lock()
	defer m.pendingConfMu.Unlock()
	pc, ok := m.pendingConfs[id]
	if ok {
		pc.Request.Headers = nil
	}
	return pc, ok
}

func (m *Manager) ListPendingConfirmations() []PendingConfirmation {
	m.pendingConfMu.Lock()
	defer m.pendingConfMu.Unlock()
	out := make([]PendingConfirmation, 0, len(m.pendingConfs))
	for _, p := range m.pendingConfs {
		p.Request.Headers = nil
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

func (m *Manager) ConfirmPendingDownload(id string, overrides *AddJobRequest) (Job, error) {
	m.pendingConfMu.Lock()
	defer m.pendingConfMu.Unlock()
	pc, ok := m.pendingConfs[id]
	if !ok {
		return Job{}, fmt.Errorf("pending confirmation %q not found", id)
	}

	req := pc.Request
	if overrides != nil {
		if overrides.Filename != "" {
			req.Filename = overrides.Filename
		}
		if overrides.SaveDir != "" {
			req.SaveDir = overrides.SaveDir
		}
		if overrides.Category != "" {
			req.Category = overrides.Category
		}
		if overrides.QueueID != "" {
			req.QueueID = overrides.QueueID
		}
		if overrides.RecipeID != "" {
			req.RecipeID = overrides.RecipeID
		}
		if overrides.BudgetMode != "" {
			req.BudgetMode = overrides.BudgetMode
		}
		if overrides.Description != "" {
			req.Description = overrides.Description
		}
		req.StartPaused = overrides.StartPaused
		req.RememberCategoryPath = overrides.RememberCategoryPath
	}
	job, err := m.AddJob(req)
	if err != nil {
		return Job{}, err
	}
	delete(m.pendingConfs, id)
	_ = m.store.DeleteBrowserPending(id)
	return job, nil
}

func (m *Manager) DismissPendingDownload(id string) bool {
	m.pendingConfMu.Lock()
	defer m.pendingConfMu.Unlock()
	_, ok := m.pendingConfs[id]
	if ok {
		delete(m.pendingConfs, id)
		_ = m.store.DeleteBrowserPending(id)
	}
	return ok
}
