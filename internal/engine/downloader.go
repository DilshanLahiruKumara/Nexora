package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
)

const (
	defaultMaxConnsPerIface = 16
	defaultProgressTick     = 400 * time.Millisecond
	headerTimeout           = 15 * time.Second
	maxChunkAttempts        = 4
)

// InterfaceSpec binds a discovered physical interface to optional cap and
// bandwidth rate limits.
type InterfaceSpec struct {
	Interface            netif.Interface
	CapBytes             int64 // 0 = unlimited
	RateLimitBytesPerSec int64 // 0 = unlimited
}

// ClientFactory builds an HTTP/1.1 client bound to iface.
type ClientFactory func(iface netif.Interface, timeout time.Duration) (*http.Client, error)

// Config configures a single download execution.
type Config struct {
	JobID                string // optional stable journal ID preserved across URL refreshes
	URL                  string
	Headers              map[string]string
	OutputPath           string
	OutputDir            string
	Interfaces           []InterfaceSpec
	GlobalLimitBps       int64
	ExternalGlobalBucket *scheduler.TokenBucket // optional shared bucket (e.g. Polite Mode)
	JobBucket            *scheduler.TokenBucket // optional per-job live speed cap
	Budget               scheduler.BoostBudgetPolicy
	MaxConnsPerIface     int
	SlidingWindowBytes   int64
	MaxBytes             int64 // optional cap on scheduled prefix [0..MaxBytes) for ranged benchmarks
	CheckpointBytes      int64 // optional override for CoalescingWriter checkpoint threshold
	StallDuration        time.Duration
	WriteHook            func(offset int64, data []byte) error
	ComputeSHA256        bool
	UseChromeTLS         bool
	Routing              dialer.RoutingConfig
	ClientFactory        ClientFactory
	Monitor              netif.Monitor
	OnProgress           func(ProgressSnapshot)
	OnResumeCapability   func(ResumeCapability)
}

// InterfaceProgress captures live per-interface progress for CLI/UI display.
type InterfaceProgress struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Kind            string  `json:"kind"`
	Metered         bool    `json:"metered"`
	Status          string  `json:"status"`
	ActiveWorkers   int     `json:"active_workers"`
	TargetWorkers   int     `json:"target_workers"`
	SpeedBps        float64 `json:"speed_bps"`
	DownloadedBytes int64   `json:"downloaded_bytes"`
	CapBytes        int64   `json:"cap_bytes"`
	Steals          int64   `json:"steals"`
}

// WorkerProgress captures live per-connection telemetry for the IDM-style
// Live Connection Breakdown Table and active X-Ray cell pulse indicators.
type WorkerProgress struct {
	WorkerID          int     `json:"worker_id"`
	InterfaceID       string  `json:"interface_id"`
	InterfaceName     string  `json:"interface_name"`
	DownloadedBytes   int64   `json:"downloaded_bytes"`
	SpeedBps          float64 `json:"speed_bps"`
	RangeStart        int64   `json:"range_start"`
	RangeEnd          int64   `json:"range_end"`
	State             string  `json:"state"`
	ActiveRegionIndex int     `json:"active_region_index"`
}

// ProgressSnapshot captures live global and per-interface download metrics.
type ProgressSnapshot struct {
	Filename             string               `json:"filename"`
	FinalPath            string               `json:"final_path"`
	TotalSize            int64                `json:"total_size"`
	DownloadedBytes      int64                `json:"downloaded_bytes"`
	ResumedBytes         int64                `json:"resumed_bytes"`
	SessionBytes         int64                `json:"session_bytes"`
	SpeedBps             float64              `json:"speed_bps"`
	ETASeconds           float64              `json:"eta_seconds"`
	FrontierOffset       int64                `json:"frontier_offset"`
	WindowEndOffset      int64                `json:"window_end_offset"`
	TotalSteals          int64                `json:"total_steals"`
	SingleStreamFallback bool                 `json:"single_stream_fallback"`
	Interfaces           []InterfaceProgress  `json:"interfaces"`
	Workers              []WorkerProgress     `json:"workers,omitempty"`
	BlockMap             []scheduler.XRayCell `json:"block_map,omitempty"`
}

// Result summarizes a completed download.
type Result struct {
	FileID               string            `json:"-"`
	FinalPath            string            `json:"final_path"`
	TotalSize            int64             `json:"total_size"`
	DownloadedBytes      int64             `json:"downloaded_bytes"`
	ResumedBytes         int64             `json:"resumed_bytes"`
	Elapsed              time.Duration     `json:"elapsed"`
	AverageBps           float64           `json:"average_bps"`
	SHA256               string            `json:"sha256,omitempty"`
	SingleStreamFallback bool              `json:"single_stream_fallback"`
	TotalSteals          int64             `json:"total_steals"`
	PeakHeapAllocBytes   uint64            `json:"peak_heap_alloc_bytes"`
	PerInterfaceBytes    map[string]int64  `json:"per_interface_bytes"`
	PerInterfaceNames    map[string]string `json:"per_interface_names"`
}

type ifaceRuntime struct {
	spec         InterfaceSpec
	id           string
	client       *http.Client
	aimd         *scheduler.AIMDController
	bucket       *scheduler.TokenBucket
	speed        *rollingSpeedMeter
	activeCount  atomic.Int32
	sessionBytes atomic.Int64

	mu          sync.Mutex
	resolvedURL string
	status      string
	ctx         context.Context
	cancel      context.CancelFunc
	failedErr   error
}

func (ir *ifaceRuntime) getResolvedURL() string {
	ir.mu.Lock()
	defer ir.mu.Unlock()
	return ir.resolvedURL
}

func (ir *ifaceRuntime) setResolvedURL(u string) {
	ir.mu.Lock()
	ir.resolvedURL = u
	ir.mu.Unlock()
}

func (ir *ifaceRuntime) getStatus() string {
	ir.mu.Lock()
	defer ir.mu.Unlock()
	return ir.status
}

// Preserve the underlying socket error for the retry UI without retaining
// a signed request URL from net/http's wrapper.
func (ir *ifaceRuntime) markDown(err error) {
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		err = requestErr.Err
	}
	ir.mu.Lock()
	ir.status = "down"
	ir.failedErr = err
	ir.mu.Unlock()
}

func (ir *ifaceRuntime) setStatus(s string) {
	ir.mu.Lock()
	ir.status = s
	ir.mu.Unlock()
}

// Download executes a crash-safe, multi-interface (or single-stream fallback)
// download of cfg.URL and returns the verified Result.
func Download(ctx context.Context, cfg Config) (*Result, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("download: URL is empty")
	}
	if len(cfg.Interfaces) == 0 {
		return nil, fmt.Errorf("download: at least one active interface is required")
	}
	if cfg.MaxConnsPerIface <= 0 {
		cfg.MaxConnsPerIface = defaultMaxConnsPerIface
	}
	if cfg.SlidingWindowBytes <= 0 {
		cfg.SlidingWindowBytes = scheduler.DefaultSlidingWindowBytes
	}
	customFactory := cfg.ClientFactory != nil
	routingCfg := cfg.Routing
	if !customFactory {
		useChromeTLS := cfg.UseChromeTLS
		cfg.ClientFactory = func(ifc netif.Interface, timeout time.Duration) (*http.Client, error) {
			return dialer.NewRoutedDownloadHTTPClient(ifc, timeout, dialer.ClientOptions{
				UseChromeTLS: useChromeTLS,
				Routing:      routingCfg,
			})
		}
	}

	sg := storage.NewSleepGuard()
	sg.Acquire()
	defer sg.Release()

	startTime := time.Now()
	globalBucket := cfg.ExternalGlobalBucket
	if globalBucket == nil {
		globalBucket = scheduler.NewTokenBucket(cfg.GlobalLimitBps)
	}

	runtimes, primaryRT, err := buildRuntimes(cfg)
	if err != nil {
		return nil, err
	}
	defer func() {
		closeAllClientIdles(runtimes)
	}()

	pre, err := PreflightWithHeaders(ctx, primaryRT.client, cfg.URL, cfg.Headers)
	if err != nil && !customFactory && !cfg.UseChromeTLS && errors.Is(err, ErrLinkExpired) && strings.Contains(err.Error(), "HTTP 403") {
		if chromeClient, cErr := dialer.NewRoutedDownloadHTTPClient(primaryRT.spec.Interface, headerTimeout, dialer.ClientOptions{UseChromeTLS: true, Routing: routingCfg}); cErr == nil {
			if retryPre, rErr := PreflightWithHeaders(ctx, chromeClient, cfg.URL, cfg.Headers); rErr == nil {
				closeAllClientIdles(runtimes)
				cfg.UseChromeTLS = true
				cfg.ClientFactory = func(ifc netif.Interface, timeout time.Duration) (*http.Client, error) {
					return dialer.NewRoutedDownloadHTTPClient(ifc, timeout, dialer.ClientOptions{
						UseChromeTLS: true,
						Routing:      routingCfg,
					})
				}
				if newRTs, newPrimary, bErr := buildRuntimes(cfg); bErr == nil {
					runtimes = newRTs
					primaryRT = newPrimary
					pre = retryPre
					err = nil
				}
			}
			chromeClient.CloseIdleConnections()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("preflight: %w", err)
	}
	if cfg.OnResumeCapability != nil {
		cfg.OnResumeCapability(pre.ResumeCapability)
	}
	primaryRT.setResolvedURL(pre.ResolvedURL)

	suggestedName := pre.SuggestedFilename
	finalPath, err := resolveOutputPath(cfg.OutputPath, cfg.OutputDir, suggestedName, cfg.JobID)
	if err != nil {
		return nil, err
	}
	if err := storage.CheckDiskSpaceAndFS(filepath.Dir(finalPath), pre.TotalSize); err != nil {
		return nil, err
	}

	dlID := cfg.JobID
	if dlID == "" {
		dlID = storage.DownloadID(cfg.URL, finalPath)
	}
	tempPath, dbPath := storage.StagingPaths(finalPath, cfg.JobID)

	journal, err := storage.OpenJournal(dbPath)
	if err != nil {
		return nil, err
	}
	journalClosed := false
	defer func() {
		if !journalClosed {
			_ = journal.Close()
		}
	}()

	if id, err := journal.PartIdentity(dlID); err != nil {
		return nil, err
	} else if id != "" {
		part, err := os.Open(storage.NormalizeLongPath(tempPath))
		if err == nil {
			actual, e := storage.FileIdentity(part)
			part.Close()
			if e != nil || actual != id {
				return nil, fmt.Errorf("staged file identity changed for %q", tempPath)
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	// Handle zero-byte files cleanly.
	if pre.TotalSize == 0 {
		f, err := os.Create(storage.NormalizeLongPath(tempPath))
		if err != nil {
			return nil, fmt.Errorf("create empty part file: %w", err)
		}
		_ = f.Sync()
		_ = f.Close()
		_ = journal.SaveDownload(storage.DownloadRecord{
			ID: dlID, URL: cfg.URL, FinalPath: finalPath, TempPath: tempPath,
			ExpectedSize: 0, BlockSize: 1, ETag: pre.ETag, LastModified: pre.LastModified,
			SupportsRange: false, State: storage.StateCompleted,
		})
		_ = journal.Close()
		journalClosed = true
		finalPath, fileID, err := storage.FinalizeUnique(tempPath, finalPath)
		if err != nil {
			return nil, err
		}
		_ = storage.RemoveSidecarFiles(dbPath)
		var sum string
		if cfg.ComputeSHA256 {
			sum, _ = computeFileSHA256(finalPath)
		}
		return &Result{
			FileID:            fileID,
			FinalPath:         finalPath,
			TotalSize:         0,
			Elapsed:           time.Since(startTime),
			SHA256:            sum,
			PerInterfaceBytes: map[string]int64{},
			PerInterfaceNames: map[string]string{},
		}, nil
	}

	// Single-stream fallback when server ignores Range or omits Content-Length.
	if !pre.SupportsRange || pre.TotalSize < 0 {
		res, err := downloadSingleStream(ctx, cfg, pre, primaryRT, globalBucket, finalPath, tempPath, dbPath, dlID, journal, &journalClosed, startTime)
		return res, err
	}

	targetSize := pre.TotalSize
	if cfg.MaxBytes > 0 && cfg.MaxBytes < targetSize {
		targetSize = cfg.MaxBytes
	}

	// Multi-interface ranged download with resume support.
	var validBlocks []storage.CompletedBlock
	var resumedBytes int64
	blockSize := scheduler.ChooseBlockSize(targetSize)

	existing, loadErr := journal.LoadDownload(dlID)
	if loadErr == nil &&
		existing.SupportsRange &&
		existing.ExpectedSize == targetSize &&
		canResumeEntity(existing, pre) {
		if _, statErr := os.Stat(storage.NormalizeLongPath(tempPath)); statErr == nil {
			partCheck, openErr := os.OpenFile(storage.NormalizeLongPath(tempPath), os.O_RDWR, 0o644)
			if openErr == nil {
				valid, _, verErr := journal.VerifyBlocks(dlID, partCheck)
				_ = partCheck.Close()
				if verErr == nil && len(valid) > 0 {
					validBlocks = valid
					blockSize = existing.BlockSize
					for _, b := range valid {
						resumedBytes += b.Length
					}
				}
			}
		}
	}

	if len(validBlocks) == 0 {
		_ = os.Remove(storage.NormalizeLongPath(tempPath))
		_ = journal.SaveDownload(storage.DownloadRecord{
			ID:            dlID,
			URL:           cfg.URL,
			FinalPath:     finalPath,
			TempPath:      tempPath,
			ExpectedSize:  targetSize,
			BlockSize:     blockSize,
			ETag:          pre.ETag,
			LastModified:  pre.LastModified,
			SupportsRange: true,
			State:         storage.StateActive,
		})
	} else {
		_ = journal.SaveDownload(storage.DownloadRecord{
			ID:            dlID,
			URL:           cfg.URL,
			FinalPath:     finalPath,
			TempPath:      tempPath,
			ExpectedSize:  targetSize,
			BlockSize:     blockSize,
			ETag:          pre.ETag,
			LastModified:  pre.LastModified,
			SupportsRange: true,
			State:         storage.StateActive,
			CreatedAt:     existing.CreatedAt,
		})
	}

	partFile, err := os.OpenFile(storage.NormalizeLongPath(tempPath), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open part file %q: %w", tempPath, err)
	}

	if err := journal.RememberPart(dlID, partFile); err != nil {
		partFile.Close()
		return nil, err
	}
	writerQueueCap := int((16 * 1024 * 1024) / blockSize)
	if writerQueueCap < 4 {
		writerQueueCap = 4
	}
	if writerQueueCap > 12 {
		writerQueueCap = 12
	}
	writer := storage.NewCoalescingWriter(dlID, partFile, journal, writerQueueCap)
	if cfg.CheckpointBytes > 0 {
		writer.SetCheckpointBytes(cfg.CheckpointBytes)
	}
	if cfg.WriteHook != nil {
		writer.SetWriteHook(cfg.WriteHook)
	}
	pool := storage.NewBufferPool(int(blockSize))

	completedIndices := make([]int64, len(validBlocks))
	for i, b := range validBlocks {
		completedIndices[i] = b.BlockIndex
	}

	schedIfaces := make([]scheduler.InterfaceConfig, 0, len(runtimes))
	for _, rt := range runtimes {
		schedIfaces = append(schedIfaces, scheduler.InterfaceConfig{
			ID:       rt.id,
			Name:     rt.spec.Interface.FriendlyName,
			Metered:  rt.spec.Interface.LikelyMetered,
			CapBytes: rt.spec.CapBytes,
			Enabled:  true,
		})
	}

	sched, err := scheduler.New(scheduler.Config{
		TotalSize:          targetSize,
		BlockSize:          blockSize,
		SlidingWindowBytes: cfg.SlidingWindowBytes,
		CompletedBlocks:    completedIndices,
		Interfaces:         schedIfaces,
		Budget:             cfg.Budget,
		StallDuration:      cfg.StallDuration,
	})
	if err != nil {
		_ = writer.Close()
		return nil, err
	}

	coord := &coordinator{
		cfg:          cfg,
		pre:          pre,
		sched:        sched,
		writer:       writer,
		pool:         pool,
		globalBucket: globalBucket,
		runtimes:     make(map[string]*ifaceRuntime, len(runtimes)),
		workers:      make(map[uint64]*workerTelemetry),
		resumedBytes: resumedBytes,
		startTime:    startTime,
		finalPath:    finalPath,
	}
	for _, rt := range runtimes {
		coord.runtimes[rt.id] = rt
	}
	coord.sampleHeap()

	runErr := coord.run(ctx)

	// Drain writer, flush Sync -> CRC32C -> WAL, and close partFile BEFORE any
	// Windows rename or SQLite cleanup.
	flushErr := writer.Flush(context.Background())
	closeErr := writer.Close()
	if runErr == nil {
		if flushErr != nil {
			runErr = flushErr
		} else if closeErr != nil {
			runErr = closeErr
		}
	}

	if runErr != nil {
		_ = journal.UpdateState(dlID, storage.StatePaused)
		_ = journal.Close()
		journalClosed = true
		return nil, runErr
	}

	if !sched.IsDone() {
		_ = journal.UpdateState(dlID, storage.StatePaused)
		_ = journal.Close()
		journalClosed = true
		return nil, fmt.Errorf("download stopped before completion (%d/%d bytes)", sched.Stats().CompletedBytes, targetSize)
	}

	_ = journal.UpdateState(dlID, storage.StateCompleted)
	_ = journal.Close()
	journalClosed = true

	finalPath, fileID, err := storage.FinalizeUnique(tempPath, finalPath)
	if err != nil {
		return nil, err
	}
	_ = storage.RemoveSidecarFiles(dbPath)
	coord.sampleHeap()

	elapsed := time.Since(startTime)
	snap := sched.Stats()
	perBytes := make(map[string]int64, len(snap.Interfaces))
	perNames := make(map[string]string, len(snap.Interfaces))
	var sessionTotal int64
	for _, st := range snap.Interfaces {
		perBytes[st.ID] = st.DownloadedBytes
		perNames[st.ID] = st.Name
		sessionTotal += st.DownloadedBytes
	}

	var sha string
	if cfg.ComputeSHA256 {
		sha, err = computeFileSHA256(finalPath)
		if err != nil {
			return nil, fmt.Errorf("compute SHA-256: %w", err)
		}
	}

	avgBps := 0.0
	if elapsed.Seconds() > 0 {
		avgBps = float64(sessionTotal) / elapsed.Seconds()
	}

	return &Result{
		FileID:             fileID,
		FinalPath:          finalPath,
		TotalSize:          targetSize,
		DownloadedBytes:    snap.CompletedBytes,
		ResumedBytes:       resumedBytes,
		Elapsed:            elapsed,
		AverageBps:         avgBps,
		SHA256:             sha,
		TotalSteals:        snap.TotalSteals,
		PeakHeapAllocBytes: coord.peakHeap.Load(),
		PerInterfaceBytes:  perBytes,
		PerInterfaceNames:  perNames,
	}, nil
}

type workerTelemetry struct {
	workerID    int
	ifaceID     string
	ifaceName   string
	downloaded  int64
	speedBps    float64
	rangeStart  int64
	rangeEnd    int64
	state       string
	activeCell  int
	lastSample  time.Time
	sampleBytes int64
}

type coordinator struct {
	verified     sync.Once
	cfg          Config
	pre          *PreflightInfo
	sched        *scheduler.Scheduler
	writer       *storage.CoalescingWriter
	pool         *storage.BufferPool
	globalBucket *scheduler.TokenBucket

	rtMu     sync.RWMutex
	runtimes map[string]*ifaceRuntime

	workersMu    sync.Mutex
	workers      map[uint64]*workerTelemetry
	nextWorkerID atomic.Int32

	resumedBytes int64
	startTime    time.Time
	finalPath    string
	peakHeap     atomic.Uint64

	fatalMu  sync.Mutex
	fatalErr error
}

func (c *coordinator) sampleHeap() {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	for {
		cur := c.peakHeap.Load()
		if ms.HeapAlloc <= cur {
			return
		}
		if c.peakHeap.CompareAndSwap(cur, ms.HeapAlloc) {
			return
		}
	}
}

func (c *coordinator) setFatal(err error) {
	if err == nil {
		return
	}
	c.fatalMu.Lock()
	if c.fatalErr == nil {
		c.fatalErr = err
	}
	c.fatalMu.Unlock()
}

func (c *coordinator) getFatal() error {
	c.fatalMu.Lock()
	defer c.fatalMu.Unlock()
	return c.fatalErr
}

func (c *coordinator) run(ctx context.Context) error {
	loopCtx, loopCancel := context.WithCancel(ctx)
	defer loopCancel()

	var workersWG sync.WaitGroup
	var monitorCh <-chan netif.InterfaceEvent
	if c.cfg.Monitor != nil {
		if sub, ok := c.cfg.Monitor.(netif.Subscriber); ok {
			var unsubscribe func()
			monitorCh, unsubscribe = sub.Subscribe()
			defer unsubscribe()
		} else {
			monitorCh = c.cfg.Monitor.Events()
		}
	}

	dispatchTicker := time.NewTicker(40 * time.Millisecond)
	defer dispatchTicker.Stop()

	progressTicker := time.NewTicker(defaultProgressTick)
	defer progressTicker.Stop()

	for {
		if c.sched.IsDone() {
			break
		}
		if err := c.getFatal(); err != nil {
			loopCancel()
			workersWG.Wait()
			return err
		}
		if err := c.writer.Err(); err != nil {
			loopCancel()
			workersWG.Wait()
			return err
		}
		if err := ctx.Err(); err != nil {
			loopCancel()
			workersWG.Wait()
			return err
		}

		c.spawnWorkers(loopCtx, &workersWG)

		// Check if every interface is exhausted/down and zero workers are running.
		if c.allBlockedAndIdle() && !c.sched.IsDone() {
			loopCancel()
			workersWG.Wait()
			var waiting bool
			// All workers have exited. Prefer an actual failure over a generic
			// interface removal when several adapters went down together.
			for _, rt := range c.runtimes {
				if rt.getStatus() == "down" {
					waiting = true
					if rt.failedErr != nil {
						return fmt.Errorf("%w: %v", ErrWaitingNetwork, rt.failedErr)
					}
				}
			}
			if waiting {
				return ErrWaitingNetwork
			}
			return fmt.Errorf("no active/uncapped interfaces remaining to complete download")
		}

		select {
		case <-ctx.Done():
			loopCancel()
			workersWG.Wait()
			return ctx.Err()

		case ev, ok := <-monitorCh:
			if !ok {
				loopCancel()
				workersWG.Wait()
				return fmt.Errorf("network monitor subscription closed; pause to avoid stale routing")
			}
			c.handleMonitorEvent(loopCtx, ev)

		case <-progressTicker.C:
			c.sampleHeap()
			c.emitProgress()

		case <-dispatchTicker.C:
		}
	}

	loopCancel()
	workersWG.Wait()
	c.emitProgress()
	return nil
}

func (c *coordinator) allBlockedAndIdle() bool {
	c.rtMu.RLock()
	defer c.rtMu.RUnlock()

	snap := c.sched.Stats()
	exhausted := make(map[string]bool, len(snap.Interfaces))
	for _, st := range snap.Interfaces {
		exhausted[st.ID] = !st.Enabled || st.CapExhausted
	}

	now := time.Now()
	for id, rt := range c.runtimes {
		if rt.activeCount.Load() > 0 {
			return false
		}
		if exhausted[id] || !c.sched.CanParticipate(id) {
			continue
		}
		st := rt.getStatus()
		if st == "down" || st == "capped" {
			continue
		}
		if rt.aimd.BackoffRemaining(now) > 0 || st == "active" || st == "degraded" {
			return false
		}
	}
	return true
}

func (c *coordinator) spawnWorkers(ctx context.Context, wg *sync.WaitGroup) {
	c.rtMu.RLock()
	rts := make([]*ifaceRuntime, 0, len(c.runtimes))
	for _, rt := range c.runtimes {
		rts = append(rts, rt)
	}
	c.rtMu.RUnlock()

	now := time.Now()
	snap := c.sched.Stats()
	ewmaByID := make(map[string]float64, len(snap.Interfaces))
	capExhaustedByID := make(map[string]bool, len(snap.Interfaces))
	for _, st := range snap.Interfaces {
		ewmaByID[st.ID] = st.EWMABps
		capExhaustedByID[st.ID] = st.CapExhausted
	}

	for _, rt := range rts {
		if capExhaustedByID[rt.id] {
			rt.setStatus("capped")
			continue
		}
		if rt.getStatus() == "down" {
			continue
		}
		active := int(rt.activeCount.Load())
		aggBps := rt.speed.Sample(now, rt.sessionBytes.Load())
		if aggBps <= 0 {
			aggBps = ewmaByID[rt.id]
		}
		if aggBps > 0 {
			rt.aimd.OnSample(now, aggBps, active)
		}
		if !rt.aimd.CanSpawn(now, active) {
			continue
		}

		lease, ok := c.sched.AcquireLease(rt.id)
		if !ok {
			if capExhaustedByID[rt.id] {
				rt.setStatus("capped")
			}
			continue
		}

		rt.mu.Lock()
		if rt.ctx == nil {
			rt.ctx, rt.cancel = context.WithCancel(ctx)
		}
		rtCtx := rt.ctx
		rt.mu.Unlock()

		rt.activeCount.Add(1)
		wg.Add(1)
		go func(r *ifaceRuntime, l *scheduler.Lease) {
			defer wg.Done()
			defer r.activeCount.Add(-1)
			defer c.sched.ReleaseLease(l.ID)
			c.runLeaseWorker(rtCtx, r, l)
		}(rt, lease)
	}
}

func (c *coordinator) handleMonitorEvent(parentCtx context.Context, ev netif.InterfaceEvent) {
	id := ev.Interface.StableID()
	c.rtMu.Lock()
	rt, exists := c.runtimes[id]
	c.rtMu.Unlock()

	switch ev.Type {
	case netif.EventRemoved:
		if exists {
			rt.setStatus("down")
			rt.mu.Lock()
			if rt.cancel != nil {
				rt.cancel()
				rt.ctx = nil
				rt.cancel = nil
			}
			rt.mu.Unlock()
		}
		c.sched.RevokeInterface(id)

	case netif.EventDegraded:
		if ev.NewState == netif.HealthDown {
			if exists {
				rt.setStatus("down")
				rt.mu.Lock()
				if rt.cancel != nil {
					rt.cancel()
					rt.ctx = nil
					rt.cancel = nil
				}
				rt.mu.Unlock()
			}
			c.sched.RevokeInterface(id)
		} else if exists {
			rt.setStatus("degraded")
		}

	case netif.EventRecovered, netif.EventAddressChanged:
		if !exists {
			return
		}
		newClient, err := c.cfg.ClientFactory(ev.Interface, headerTimeout)
		if err != nil {
			return
		}
		rt.mu.Lock()
		if rt.cancel != nil {
			rt.cancel()
		}
		rt.client.CloseIdleConnections()
		rt.client = newClient
		rt.spec.Interface = ev.Interface
		rt.resolvedURL = c.pre.OriginalURL // re-resolve per new IP on next request
		rt.ctx, rt.cancel = context.WithCancel(parentCtx)
		rt.status = "active"
		rt.failedErr = nil
		rt.mu.Unlock()

		c.sched.AddOrUpdateInterface(scheduler.InterfaceConfig{
			ID:       id,
			Name:     ev.Interface.FriendlyName,
			Metered:  ev.Interface.LikelyMetered,
			CapBytes: rt.spec.CapBytes,
			Enabled:  true,
		})
	}
}

func (c *coordinator) registerWorker(lease *scheduler.Lease, rt *ifaceRuntime) *workerTelemetry {
	startOff, _ := lease.BlockRange(lease.StartBlock)
	_, endExcl := lease.BlockRange(lease.EndBlock)
	rt.mu.Lock()
	name := rt.spec.Interface.FriendlyName
	rt.mu.Unlock()
	wt := &workerTelemetry{
		workerID:   int(c.nextWorkerID.Add(1)),
		ifaceID:    rt.id,
		ifaceName:  name,
		rangeStart: startOff,
		rangeEnd:   endExcl - 1,
		state:      "Connecting...",
		activeCell: c.regionCellForOffset(startOff),
		lastSample: time.Now(),
	}
	c.workersMu.Lock()
	c.workers[lease.ID] = wt
	c.workersMu.Unlock()
	return wt
}

func (c *coordinator) unregisterWorker(leaseID uint64) {
	c.workersMu.Lock()
	delete(c.workers, leaseID)
	c.workersMu.Unlock()
}

func (c *coordinator) regionCellForOffset(off int64) int {
	if c.pre == nil || c.pre.TotalSize <= 0 || off <= 0 {
		return 0
	}
	idx := int((off * 120) / c.pre.TotalSize)
	if idx < 0 {
		return 0
	}
	if idx >= 120 {
		return 119
	}
	return idx
}

func (c *coordinator) runLeaseWorker(ctx context.Context, rt *ifaceRuntime, lease *scheduler.Lease) {
	wt := c.registerWorker(lease, rt)
	defer c.unregisterWorker(lease.ID)

	curBlock := lease.StartBlock
	curEnd := lease.EndBlock
	resolved := rt.getResolvedURL()
	if resolved == "" {
		resolved = c.pre.ResolvedURL
	}

	for attempt := 0; attempt < maxChunkAttempts && curBlock <= curEnd; attempt++ {
		if ctx.Err() != nil {
			return
		}
		latestEnd, ok := c.sched.RefreshLease(lease.ID, lease.Generation)
		if !ok {
			return
		}
		curEnd = latestEnd
		if curBlock > curEnd {
			return
		}

		startOff, _ := lease.BlockRange(curBlock)
		_, endOffExclusive := lease.BlockRange(curEnd)
		endOff := endOffExclusive - 1

		c.workersMu.Lock()
		wt.rangeStart = startOff
		wt.rangeEnd = endOff
		wt.activeCell = c.regionCellForOffset(startOff)
		if attempt > 0 {
			wt.state = "Retrying"
		} else {
			wt.state = "Send GET..."
		}
		c.workersMu.Unlock()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolved, nil)
		if err != nil {
			c.setFatal(err)
			return
		}
		applyCustomHeaders(req, c.cfg.Headers)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", startOff, endOff))
		req.Header.Set("Accept-Encoding", "identity")
		if req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", "Nexora/0.2")
		}
		if IsStrongETag(c.pre.ETag) && resolved == c.pre.ResolvedURL {
			req.Header.Set("If-Range", c.pre.ETag)
		}

		rt.mu.Lock()
		client := rt.client
		rt.mu.Unlock()

		resp, err := security.ScopedClient(client, c.cfg.URL).Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if attempt == maxChunkAttempts-1 {
				if IsTransientNetworkError(err) {
					rt.markDown(err)
					c.sched.RevokeInterface(rt.id)
				} else {
					c.setFatal(err)
				}
				return
			}
			rt.aimd.OnTimeout(time.Now())
			if c.cfg.Monitor != nil {
				c.cfg.Monitor.ReportFailure(rt.id, err.Error())
			}
			c.workersMu.Lock()
			wt.state = "Retrying"
			c.workersMu.Unlock()
			continue
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusGone {
			_ = resp.Body.Close()
			c.setFatal(fmt.Errorf("%w: HTTP %d", ErrLinkExpired, resp.StatusCode))
			return
		}

		// Handle IP-bound CDN signed URL 403 by resolving redirects from OriginalURL on this interface;
		// if re-resolution also returns 401/403/410 (or already re-resolved), treat link as expired.
		if resp.StatusCode == http.StatusForbidden {
			_ = resp.Body.Close()
			newURL, rErr := ResolveInterfaceURLWithHeaders(ctx, client, c.pre.OriginalURL, c.cfg.Headers)
			if rErr == nil && newURL != "" && newURL != resolved {
				resolved = newURL
				rt.setResolvedURL(newURL)
				continue
			}
			if errors.Is(rErr, ErrLinkExpired) || newURL == resolved {
				c.setFatal(fmt.Errorf("%w: HTTP 403", ErrLinkExpired))
				return
			}
			if IsTransientNetworkError(rErr) {
				rt.markDown(rErr)
				c.sched.RevokeInterface(rt.id)
				return
			}
			rt.aimd.OnThrottle(time.Now(), 2*time.Second)
			if c.cfg.Monitor != nil {
				c.cfg.Monitor.ReportFailure(rt.id, "HTTP 403")
			}
			return
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			ra, _ := scheduler.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			_ = resp.Body.Close()
			rt.aimd.OnThrottle(time.Now(), ra)
			return
		}

		if resp.StatusCode == http.StatusOK {
			respETag := strings.TrimSpace(resp.Header.Get("ETag"))
			_ = resp.Body.Close()
			if IsStrongETag(c.pre.ETag) && respETag != "" && respETag != c.pre.ETag {
				c.setFatal(fmt.Errorf("%w: If-Range rejected with ETag %q (expected %q)", ErrEntityMismatch, respETag, c.pre.ETag))
				return
			}
			c.setFatal(fmt.Errorf("server returned HTTP 200 OK instead of 206 Partial Content during ranged transfer"))
			return
		}

		if resp.StatusCode != http.StatusPartialContent {
			_ = resp.Body.Close()
			if attempt == maxChunkAttempts-1 {
				c.setFatal(fmt.Errorf("ranged transfer HTTP %d", resp.StatusCode))
				return
			}
			rt.aimd.OnTimeout(time.Now())
			continue
		}

		crStart, crEnd, crTotal, crErr := ParseContentRange(resp.Header.Get("Content-Range"))
		if crErr != nil || crStart != startOff || crEnd != endOff || (resp.ContentLength >= 0 && resp.ContentLength != endOff-startOff+1) {
			_ = resp.Body.Close()
			if attempt == maxChunkAttempts-1 {
				c.setFatal(fmt.Errorf("invalid response for range %d-%d", startOff, endOff))
				return
			}
			rt.aimd.OnTimeout(time.Now())
			continue
		}
		if err := VerifyEntityMatch(c.pre.TotalSize, c.pre.ETag, c.pre.LastModified, resp, crTotal); err != nil {
			_ = resp.Body.Close()
			c.setFatal(err)
			return
		}

		c.workersMu.Lock()
		if lease.IsDuplicate || lease.StolenFrom != 0 {
			wt.state = "Tail-Stealing"
		} else {
			wt.state = "Receiving data..."
		}
		c.workersMu.Unlock()

		lr := scheduler.NewLimitedReader(ctx, resp.Body, rt.bucket, c.globalBucket, c.cfg.JobBucket)
		streamErr := c.consumeBlocksFromStream(ctx, rt, lease, wt, lr, &curBlock, &curEnd)
		_ = resp.Body.Close()

		if streamErr == nil {
			if c.cfg.Monitor != nil {
				c.cfg.Monitor.ReportSuccess(rt.id)
			}
			return
		}
		if ctx.Err() != nil {
			return
		}
		rt.aimd.OnTimeout(time.Now())
		if c.cfg.Monitor != nil {
			c.cfg.Monitor.ReportFailure(rt.id, streamErr.Error())
		}
		if attempt == maxChunkAttempts-1 && IsTransientNetworkError(streamErr) {
			rt.markDown(streamErr)
			c.sched.RevokeInterface(rt.id)
			return
		}
	}
}

func (c *coordinator) consumeBlocksFromStream(
	ctx context.Context,
	rt *ifaceRuntime,
	lease *scheduler.Lease,
	wt *workerTelemetry,
	r io.Reader,
	curBlock *int64,
	curEnd *int64,
) error {
	for *curBlock <= *curEnd {
		latestEnd, ok := c.sched.RefreshLease(lease.ID, lease.Generation)
		if !ok {
			return nil
		}
		*curEnd = latestEnd
		if *curBlock > *curEnd {
			return nil
		}

		bIdx := *curBlock
		bStart, bEnd := lease.BlockRange(bIdx)
		bLen := int(bEnd - bStart)

		c.workersMu.Lock()
		wt.activeCell = c.regionCellForOffset(bStart)
		c.workersMu.Unlock()

		buf := c.pool.Get()
		if cap(buf) < bLen {
			buf = make([]byte, bLen)
		}
		target := buf[:bLen]

		readStart := time.Now()
		readOff := 0
		for readOff < bLen {
			stepEnd := readOff + 64*1024
			if stepEnd > bLen {
				stepEnd = bLen
			}
			n, err := r.Read(target[readOff:stepEnd])
			if n > 0 {
				readOff += n
				rt.sessionBytes.Add(int64(n))
				elapsed := time.Since(readStart).Seconds()
				instBps := 0.0
				if elapsed > 0 {
					instBps = float64(readOff) / elapsed
				}
				c.sched.RecordProgress(lease.ID, lease.Generation, int64(n), instBps)

				now := time.Now()
				c.workersMu.Lock()
				wt.downloaded += int64(n)
				wt.sampleBytes += int64(n)
				dt := now.Sub(wt.lastSample).Seconds()
				if dt >= 0.15 {
					curInst := float64(wt.sampleBytes) / dt
					if wt.speedBps == 0 {
						wt.speedBps = curInst
					} else {
						wt.speedBps = 0.35*curInst + 0.65*wt.speedBps
					}
					wt.sampleBytes = 0
					wt.lastSample = now
				} else if wt.speedBps == 0 {
					wt.speedBps = instBps
				}
				c.workersMu.Unlock()
			}
			if err != nil {
				if errors.Is(err, io.EOF) && readOff == bLen {
					break
				}
				c.pool.Put(buf)
				return err
			}
		}

		completed, writeErr := c.sched.WriteAndComplete(lease.ID, lease.Generation, bIdx, int64(bLen), func() error {
			return c.writer.WriteBlockAndWait(ctx, storage.BlockWrite{
				BlockIndex: bIdx,
				Offset:     bStart,
				Data:       target,
				IfaceID:    rt.id,
				Release:    func() { c.pool.Put(buf) },
			})
		})
		if writeErr != nil {
			c.setFatal(writeErr)
			return writeErr
		}
		if !completed {
			c.pool.Put(buf)
			return nil
		}

		if c.cfg.OnResumeCapability != nil && c.pre.ResumeCapability != ResumeVerified {
			c.verified.Do(func() { c.cfg.OnResumeCapability(ResumeVerified) })
		}
		*curBlock++
	}
	return nil
}

func (c *coordinator) emitProgress() {
	if c.cfg.OnProgress == nil {
		return
	}
	snap := c.sched.Stats()
	now := time.Now()

	var sessionTotal int64
	var speedBps float64
	ifaces := make([]InterfaceProgress, 0, len(snap.Interfaces))
	for _, st := range snap.Interfaces {
		c.rtMu.RLock()
		rt := c.runtimes[st.ID]
		c.rtMu.RUnlock()
		var activeW, targetW int
		var kind, status string
		var ifaceSpeed float64
		if rt != nil {
			activeW = int(rt.activeCount.Load())
			targetW = rt.aimd.TargetWorkers()
			rt.mu.Lock()
			kind = string(rt.spec.Interface.Kind)
			rt.mu.Unlock()
			status = rt.getStatus()
			sb := rt.sessionBytes.Load()
			sessionTotal += sb
			ifaceSpeed = rt.speed.Sample(now, sb)
		}
		speedBps += ifaceSpeed
		ifaces = append(ifaces, InterfaceProgress{
			ID:              st.ID,
			Name:            st.Name,
			Kind:            kind,
			Metered:         st.Metered,
			Status:          status,
			ActiveWorkers:   activeW,
			TargetWorkers:   targetW,
			SpeedBps:        ifaceSpeed,
			DownloadedBytes: st.DownloadedBytes,
			CapBytes:        st.CapBytes,
			Steals:          st.Steals,
		})
	}

	eta := 0.0
	if speedBps > 0 && snap.TotalSize > snap.CompletedBytes {
		eta = float64(snap.TotalSize-snap.CompletedBytes) / speedBps
	}

	c.workersMu.Lock()
	workerList := make([]WorkerProgress, 0, len(c.workers))
	for _, w := range c.workers {
		workerList = append(workerList, WorkerProgress{
			WorkerID:          w.workerID,
			InterfaceID:       w.ifaceID,
			InterfaceName:     w.ifaceName,
			DownloadedBytes:   w.downloaded,
			SpeedBps:          w.speedBps,
			RangeStart:        w.rangeStart,
			RangeEnd:          w.rangeEnd,
			State:             w.state,
			ActiveRegionIndex: w.activeCell,
		})
	}
	c.workersMu.Unlock()
	sort.Slice(workerList, func(i, j int) bool {
		return workerList[i].WorkerID < workerList[j].WorkerID
	})

	c.cfg.OnProgress(ProgressSnapshot{
		Filename:        filepath.Base(c.finalPath),
		FinalPath:       c.finalPath,
		TotalSize:       snap.TotalSize,
		DownloadedBytes: snap.CompletedBytes,
		ResumedBytes:    c.resumedBytes,
		SessionBytes:    sessionTotal,
		SpeedBps:        speedBps,
		ETASeconds:      eta,
		FrontierOffset:  snap.FrontierOffset,
		WindowEndOffset: snap.WindowEndOffset,
		TotalSteals:     snap.TotalSteals,
		Interfaces:      ifaces,
		Workers:         workerList,
		BlockMap:        c.sched.BlockMap(120),
	})
}

var ErrAdapterCap = errors.New("adapter byte cap reached before the single-stream download could finish")

func downloadSingleStream(
	ctx context.Context,
	cfg Config,
	pre *PreflightInfo,
	primaryRT *ifaceRuntime,
	globalBucket *scheduler.TokenBucket,
	finalPath, tempPath, dbPath, dlID string,
	journal *storage.Journal,
	journalClosed *bool,
	startTime time.Time,
) (*Result, error) {
	if cfg.OnResumeCapability != nil && pre.ResumeCapability != ResumeSingleStream {
		cfg.OnResumeCapability(ResumeSingleStream)
	}
	limit := primaryRT.spec.CapBytes
	if limit > 0 && pre.TotalSize > limit {
		return nil, ErrAdapterCap
	}
	_ = journal.SaveDownload(storage.DownloadRecord{
		ID:            dlID,
		URL:           cfg.URL,
		FinalPath:     finalPath,
		TempPath:      tempPath,
		ExpectedSize:  pre.TotalSize,
		BlockSize:     1,
		ETag:          pre.ETag,
		LastModified:  pre.LastModified,
		SupportsRange: false,
		State:         storage.StateActive,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pre.ResolvedURL, nil)
	if err != nil {
		return nil, err
	}
	applyCustomHeaders(req, cfg.Headers)
	req.Header.Set("Accept-Encoding", "identity")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Nexora/0.2")
	}

	resp, err := security.ScopedClient(primaryRT.client, cfg.URL).Do(req)
	if err != nil {
		return nil, fmt.Errorf("single-stream GET: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("single-stream GET returned HTTP %d", resp.StatusCode)
	}
	if err := VerifyEntityMatch(pre.TotalSize, pre.ETag, pre.LastModified, resp, resp.ContentLength); err != nil {
		return nil, err
	}

	if limit > 0 && resp.ContentLength > limit {
		return nil, ErrAdapterCap
	}
	outFile, err := os.Create(storage.NormalizeLongPath(tempPath)) // truncate only after validating response
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	if err := journal.RememberPart(dlID, outFile); err != nil {
		outFile.Close()
		return nil, err
	}
	fileClosed := false
	defer func() {
		if !fileClosed {
			_ = outFile.Close()
		}
	}()

	lr := scheduler.NewLimitedReader(ctx, resp.Body, primaryRT.bucket, globalBucket, cfg.JobBucket)
	buf := make([]byte, 256*1024)
	var written int64
	lastTick := time.Now()
	speedMeter := newRollingSpeedMeter(startTime)

	for {
		// Do not manufacture EOF with LimitReader. At the exact limit we
		// require real EOF or a validated response length before publication.
		if limit > 0 {
			remaining := limit - written
			if remaining == 0 {
				if resp.ContentLength == written {
					break
				}
				return nil, ErrAdapterCap
			}
			buf = buf[:min(int64(len(buf)), remaining)]
		}
		n, rErr := lr.Read(buf)
		if n > 0 {
			if _, wErr := outFile.Write(buf[:n]); wErr != nil {
				return nil, fmt.Errorf("single-stream write: %w", wErr)
			}
			written += int64(n)
			primaryRT.sessionBytes.Add(int64(n))

			if cfg.OnProgress != nil && time.Since(lastTick) >= defaultProgressTick {
				now := time.Now()
				lastTick = now
				spd := speedMeter.Sample(now, written)
				eta := 0.0
				if spd > 0 && pre.TotalSize > written {
					eta = float64(pre.TotalSize-written) / spd
				}
				cfg.OnProgress(ProgressSnapshot{
					Filename:             filepath.Base(finalPath),
					FinalPath:            finalPath,
					TotalSize:            pre.TotalSize,
					DownloadedBytes:      written,
					SessionBytes:         written,
					SpeedBps:             spd,
					ETASeconds:           eta,
					SingleStreamFallback: true,
					Interfaces: []InterfaceProgress{{
						ID:              primaryRT.id,
						Name:            primaryRT.spec.Interface.FriendlyName,
						Kind:            string(primaryRT.spec.Interface.Kind),
						Metered:         primaryRT.spec.Interface.LikelyMetered,
						Status:          "single-stream",
						ActiveWorkers:   1,
						TargetWorkers:   1,
						SpeedBps:        spd,
						DownloadedBytes: written,
						CapBytes:        primaryRT.spec.CapBytes,
					}},
					Workers: []WorkerProgress{{
						WorkerID:          1,
						InterfaceID:       primaryRT.id,
						InterfaceName:     primaryRT.spec.Interface.FriendlyName,
						DownloadedBytes:   written,
						SpeedBps:          spd,
						RangeStart:        0,
						RangeEnd:          pre.TotalSize - 1,
						State:             "Receiving data...",
						ActiveRegionIndex: 0,
					}},
				})
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("single-stream read: %w", rErr)
		}
	}

	if pre.TotalSize >= 0 && written != pre.TotalSize {
		return nil, fmt.Errorf("single-stream size mismatch: received %d bytes, expected %d", written, pre.TotalSize)
	}
	if err := outFile.Sync(); err != nil {
		return nil, fmt.Errorf("sync single-stream file: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return nil, err
	}
	fileClosed = true

	_ = journal.UpdateState(dlID, storage.StateCompleted)
	_ = journal.Close()
	*journalClosed = true

	finalPath, fileID, err := storage.FinalizeUnique(tempPath, finalPath)
	if err != nil {
		return nil, err
	}
	_ = storage.RemoveSidecarFiles(dbPath)

	var sha string
	if cfg.ComputeSHA256 {
		sha, err = computeFileSHA256(finalPath)
		if err != nil {
			return nil, fmt.Errorf("compute SHA-256: %w", err)
		}
	}

	elapsed := time.Since(startTime)
	avg := 0.0
	if elapsed.Seconds() > 0 {
		avg = float64(written) / elapsed.Seconds()
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	return &Result{
		FileID:               fileID,
		FinalPath:            finalPath,
		TotalSize:            written,
		DownloadedBytes:      written,
		Elapsed:              elapsed,
		AverageBps:           avg,
		SHA256:               sha,
		SingleStreamFallback: true,
		PeakHeapAllocBytes:   ms.HeapAlloc,
		PerInterfaceBytes:    map[string]int64{primaryRT.id: written},
		PerInterfaceNames:    map[string]string{primaryRT.id: primaryRT.spec.Interface.FriendlyName},
	}, nil
}

func buildRuntimes(cfg Config) ([]*ifaceRuntime, *ifaceRuntime, error) {
	var runtimes []*ifaceRuntime
	var primary *ifaceRuntime
	var clientErr error

	for _, spec := range cfg.Interfaces {
		client, err := cfg.ClientFactory(spec.Interface, headerTimeout)
		if err != nil {
			clientErr = err
			continue
		}

		rt := &ifaceRuntime{
			spec:   spec,
			id:     spec.Interface.StableID(),
			client: client,
			aimd:   scheduler.NewInterfaceAIMDController(cfg.MaxConnsPerIface, spec.Interface.LikelyMetered),
			bucket: scheduler.NewTokenBucket(spec.RateLimitBytesPerSec),
			speed:  newRollingSpeedMeter(time.Now()),
			status: "active",
		}
		runtimes = append(runtimes, rt)
		if primary == nil || (!spec.Interface.LikelyMetered && spec.CapBytes == 0 && (primary.spec.Interface.LikelyMetered || primary.spec.CapBytes > 0)) {
			primary = rt
		}
	}

	if len(runtimes) == 0 {
		if clientErr != nil {
			return nil, nil, fmt.Errorf("initialize interface client: %w", clientErr)
		}
		return nil, nil, ErrWaitingNetwork
	}
	return runtimes, primary, nil
}

func closeAllClientIdles(rts []*ifaceRuntime) {
	for _, rt := range rts {
		if rt.client != nil {
			rt.client.CloseIdleConnections()
		}
	}
}

func resolveOutputPath(explicitPath, outputDir, suggestedName, jobID string) (string, error) {
	if explicitPath != "" {
		absExplicit, err := filepath.Abs(explicitPath)
		if err != nil {
			return "", err
		}
		// If queued with an opaque UUID/extensionless name before redirect headers arrived,
		// upgrade to the resolved real filename cleanly as long as no partial state exists yet.
		if suggestedName != "" &&
			storage.LooksLikeOpaqueFilename(filepath.Base(absExplicit)) &&
			!storage.LooksLikeOpaqueFilename(suggestedName) {
			partPath, dbPath := storage.StagingPaths(absExplicit, jobID)
			_, errPart := os.Stat(partPath)
			_, errDB := os.Stat(dbPath)
			_, errFinal := os.Stat(absExplicit)
			if os.IsNotExist(errPart) && os.IsNotExist(errDB) && os.IsNotExist(errFinal) {
				return filepath.Abs(filepath.Join(filepath.Dir(absExplicit), storage.SanitizeFilename(suggestedName)))
			}
		}
		return absExplicit, nil
	}
	dir := outputDir
	if dir == "" {
		dir = "."
	}
	return filepath.Abs(filepath.Join(dir, suggestedName))
}

func canResumeEntity(existing storage.DownloadRecord, pre *PreflightInfo) bool {
	if existing.ETag != "" && pre.ETag != "" {
		if existing.ETag == pre.ETag {
			return true
		}
		return false
	}
	if existing.LastModified != "" && pre.LastModified != "" {
		return existing.LastModified == pre.LastModified
	}
	return true
}

func computeFileSHA256(path string) (string, error) {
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

var _ = sql.ErrNoRows
