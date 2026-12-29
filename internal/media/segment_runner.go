package media

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
	_ "modernc.org/sqlite"
)

var castagnoliTable = crc32.MakeTable(crc32.Castagnoli)

// SegmentRunConfig configures crash-safe multi-interface HLS/DASH segment execution.
type SegmentRunConfig struct {
	OriginURL            string
	JobID                string
	Title                string
	OutputPath           string
	InitSegment          *MediaSegment
	Segments             []MediaSegment
	Headers              map[string]string
	Interfaces           []engine.InterfaceSpec
	GlobalLimitBps       int64
	ExternalGlobalBucket *scheduler.TokenBucket
	Budget               scheduler.BoostBudgetPolicy
	MaxConnsPerIface     int
	UseChromeTLS         bool
	Routing              dialer.RoutingConfig
	ComputeSHA256        bool
	ClientFactory        engine.ClientFactory
	OnProgress           func(engine.ProgressSnapshot)
}

// SegmentRunResult summarizes a completed multi-interface HLS/DASH segment run.
type SegmentRunResult struct {
	FileID            string            `json:"-"`
	FinalPath         string            `json:"final_path"`
	TotalSegments     int               `json:"total_segments"`
	ResumedSegments   int               `json:"resumed_segments"`
	TotalBytes        int64             `json:"total_bytes"`
	ResumedBytes      int64             `json:"resumed_bytes"`
	Elapsed           time.Duration     `json:"elapsed"`
	AverageBps        float64           `json:"average_bps"`
	SHA256            string            `json:"sha256,omitempty"`
	PerInterfaceBytes map[string]int64  `json:"per_interface_bytes"`
	PerInterfaceNames map[string]string `json:"per_interface_names"`
}

type segIfaceState struct {
	id         string
	spec       engine.InterfaceSpec
	client     *http.Client
	bucket     *scheduler.TokenBucket
	downloaded atomic.Int64
	reserved   atomic.Int64
	active     atomic.Int32
	ewmaBps    float64
	ewmaMu     sync.Mutex
}

// RunSegmentedDownload downloads init+ordered media segments concurrently across
// active network interfaces with Boost Budget, Polite Mode global bucket support,
// AES-128 decryption, X-Ray progress telemetry, and SQLite WAL segment resume.
func RunSegmentedDownload(ctx context.Context, cfg SegmentRunConfig) (*SegmentRunResult, error) {
	if len(cfg.Segments) == 0 {
		return nil, fmt.Errorf("segment runner: at least one segment is required")
	}
	if len(cfg.Interfaces) == 0 {
		return nil, fmt.Errorf("segment runner: at least one active interface is required")
	}
	if cfg.OutputPath == "" {
		return nil, fmt.Errorf("segment runner: OutputPath is required")
	}
	if cfg.MaxConnsPerIface <= 0 {
		cfg.MaxConnsPerIface = 4
	}
	if cfg.ClientFactory == nil {
		useChrome := cfg.UseChromeTLS
		routingCfg := cfg.Routing
		cfg.ClientFactory = func(ifc netif.Interface, timeout time.Duration) (*http.Client, error) {
			return dialer.NewRoutedDownloadHTTPClient(ifc, timeout, dialer.ClientOptions{
				UseChromeTLS: useChrome,
				Routing:      routingCfg,
			})
		}
	}

	budget := cfg.Budget.Normalize()
	startTime := time.Now()

	absOut, err := filepath.Abs(cfg.OutputPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absOut), 0o755); err != nil {
		return nil, err
	}
	jobKey := cfg.JobID
	if jobKey == "" {
		jobKey = storage.DownloadID(cfg.Segments[0].URL, absOut)
	}
	segDir, release, err := OpenStage(filepath.Dir(absOut), "segments:"+jobKey)
	if err != nil {
		return nil, err
	}
	finished := false
	defer func() { release(finished) }()
	db, err := openSegmentJournal(filepath.Join(segDir, "segments.db"))
	if err != nil {
		return nil, err
	}
	dbClosed := false
	defer func() {
		if !dbClosed {
			_ = db.Close()
		}
	}()

	// Verify previously committed segments on disk via CRC32C (heal any torn files).
	doneMap, segOwners, resumedSegs, resumedBytes := verifyJournaledSegments(db, segDir, len(cfg.Segments))

	globalBucket := cfg.ExternalGlobalBucket
	if globalBucket == nil {
		globalBucket = scheduler.NewTokenBucket(cfg.GlobalLimitBps)
	}

	var runtimes []*segIfaceState
	hasUnlimited := false
	for _, spec := range cfg.Interfaces {
		if !spec.Interface.LikelyMetered {
			hasUnlimited = true
		}
		client, cErr := cfg.ClientFactory(spec.Interface, 20*time.Second)
		if cErr != nil {
			continue
		}
		capBytes := spec.CapBytes
		if spec.Interface.LikelyMetered && budget.MeteredCapBytes > 0 {
			if capBytes == 0 || budget.MeteredCapBytes < capBytes {
				capBytes = budget.MeteredCapBytes
			}
		}
		specCopy := spec
		specCopy.CapBytes = capBytes
		runtimes = append(runtimes, &segIfaceState{
			id:     spec.Interface.StableID(),
			spec:   specCopy,
			client: security.ScopedClient(client, cfg.OriginURL),
			bucket: scheduler.NewTokenBucket(spec.RateLimitBytesPerSec),
		})
	}
	if len(runtimes) == 0 {
		return nil, fmt.Errorf("segment runner: failed to initialize HTTP clients on any interface")
	}
	defer func() {
		for _, rt := range runtimes {
			rt.client.CloseIdleConnections()
		}
	}()

	// Fetch InitSegment if present and not yet staged.
	initPath := filepath.Join(segDir, "init.bin")
	if cfg.InitSegment != nil {
		if _, stErr := os.Stat(initPath); stErr != nil {
			if err := downloadInitSegment(ctx, runtimes[0].client, cfg.InitSegment, cfg.Headers, initPath); err != nil {
				return nil, fmt.Errorf("download init segment: %w", err)
			}
		}
	}

	// Track per-segment state for scheduling, X-Ray block map, and key caching.
	totalSegs := len(cfg.Segments)
	segStates := make([]string, totalSegs) // "pending", "active", "done"
	segIface := make([]string, totalSegs)
	segSizes := make([]int64, totalSegs)
	pendingQueue := make([]int, 0, totalSegs)
	for i := 0; i < totalSegs; i++ {
		if sz, ok := doneMap[i]; ok {
			segStates[i] = "done"
			segIface[i] = segOwners[i]
			segSizes[i] = sz
		} else {
			segStates[i] = "pending"
			pendingQueue = append(pendingQueue, i)
		}
	}

	var mu sync.Mutex
	var keyCache = make(map[string][]byte)
	var firstErr error
	var meteredBytesUsed atomic.Int64
	var completedCount atomic.Int32
	completedCount.Store(int32(resumedSegs))
	var sessionBytes atomic.Int64

	setErr := func(e error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		mu.Unlock()
	}

	getKey := func(ctx context.Context, client *http.Client, keyURI string) ([]byte, error) {
		if keyURI == "" {
			return nil, nil
		}
		mu.Lock()
		if k, ok := keyCache[keyURI]; ok {
			mu.Unlock()
			return k, nil
		}
		mu.Unlock()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, keyURI, nil)
		if err != nil {
			return nil, err
		}
		applyHeaders(req, cfg.Headers)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch AES-128 key %s: HTTP %d", keyURI, resp.StatusCode)
		}
		key, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if err != nil {
			return nil, err
		}
		if len(key) != 16 {
			return nil, fmt.Errorf("expected 16-byte AES-128 key from %s, got %d", keyURI, len(key))
		}
		mu.Lock()
		keyCache[keyURI] = key
		mu.Unlock()
		return key, nil
	}

	canPullOnInterface := func(rt *segIfaceState) bool {
		if rt.spec.Interface.LikelyMetered {
			switch budget.Mode {
			case scheduler.BudgetPrimaryOnly:
				if hasUnlimited {
					return false
				}
			case scheduler.BudgetTailRescue:
				if hasUnlimited {
					pctDone := float64(completedCount.Load()) / float64(totalSegs)
					if pctDone < budget.TailThresholdPct {
						return false
					}
				}
			}
			if budget.MeteredCapBytes > 0 && meteredBytesUsed.Load()+rt.reserved.Load() >= budget.MeteredCapBytes {
				return false
			}
		}
		if rt.spec.CapBytes > 0 && rt.downloaded.Load()+rt.reserved.Load() >= rt.spec.CapBytes {
			return false
		}
		return true
	}

	popNextSegment := func(rt *segIfaceState) (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if firstErr != nil || len(pendingQueue) == 0 {
			return 0, false
		}
		if !canPullOnInterface(rt) {
			return 0, false
		}
		idx := pendingQueue[0]
		pendingQueue = pendingQueue[1:]
		segStates[idx] = "active"
		segIface[idx] = rt.id
		// Reserve nominal 1 MiB credit so concurrent metered workers cannot overshoot caps.
		rt.reserved.Add(1024 * 1024)
		return idx, true
	}

	requeueSegment := func(idx int, rt *segIfaceState) {
		mu.Lock()
		segStates[idx] = "pending"
		segIface[idx] = ""
		pendingQueue = append([]int{idx}, pendingQueue...)
		mu.Unlock()
		rt.reserved.Add(-1024 * 1024)
	}

	emitProgress := func() {
		if cfg.OnProgress == nil {
			return
		}
		mu.Lock()
		doneSegs := int(completedCount.Load())
		var knownDoneBytes int64
		for i := 0; i < totalSegs; i++ {
			if segStates[i] == "done" {
				knownDoneBytes += segSizes[i]
			}
		}
		avgSegSize := int64(512 * 1024)
		if doneSegs > 0 && knownDoneBytes > 0 {
			avgSegSize = knownDoneBytes / int64(doneSegs)
		}
		estTotal := knownDoneBytes + int64(totalSegs-doneSegs)*avgSegSize

		// Coalesce into up to 64 X-Ray cells.
		cellsCount := totalSegs
		if cellsCount > 64 {
			cellsCount = 64
		}
		cells := make([]scheduler.XRayCell, cellsCount)
		for c := 0; c < cellsCount; c++ {
			lo := (c * totalSegs) / cellsCount
			hi := ((c + 1) * totalSegs) / cellsCount
			if hi <= lo {
				hi = lo + 1
			}
			state := "done"
			owner := ""
			hasActive := false
			hasPending := false
			for s := lo; s < hi; s++ {
				if owner == "" && segIface[s] != "" {
					owner = segIface[s]
				}
				if segStates[s] == "active" {
					hasActive = true
					owner = segIface[s]
				} else if segStates[s] == "pending" {
					hasPending = true
				}
			}
			if hasActive {
				state = "active"
			} else if hasPending {
				state = "pending"
			}
			cells[c] = scheduler.XRayCell{
				Index:       c,
				State:       state,
				IfaceID:     owner,
				StartOffset: int64(lo),
				EndOffset:   int64(hi),
			}
		}
		mu.Unlock()

		var totalSpeed float64
		ifProgs := make([]engine.InterfaceProgress, 0, len(runtimes))
		for _, rt := range runtimes {
			rt.ewmaMu.Lock()
			spd := rt.ewmaBps
			rt.ewmaMu.Unlock()
			totalSpeed += spd
			ifProgs = append(ifProgs, engine.InterfaceProgress{
				ID:              rt.id,
				Name:            rt.spec.Interface.FriendlyName,
				Kind:            string(rt.spec.Interface.Kind),
				Metered:         rt.spec.Interface.LikelyMetered,
				Status:          "active",
				ActiveWorkers:   int(rt.active.Load()),
				TargetWorkers:   cfg.MaxConnsPerIface,
				SpeedBps:        spd,
				DownloadedBytes: rt.downloaded.Load(),
				CapBytes:        rt.spec.CapBytes,
			})
		}

		eta := 0.0
		if totalSpeed > 0 && estTotal > knownDoneBytes {
			eta = float64(estTotal-knownDoneBytes) / totalSpeed
		}

		cfg.OnProgress(engine.ProgressSnapshot{
			Filename:        filepath.Base(absOut),
			FinalPath:       absOut,
			TotalSize:       estTotal,
			DownloadedBytes: knownDoneBytes,
			ResumedBytes:    resumedBytes,
			SessionBytes:    sessionBytes.Load(),
			SpeedBps:        totalSpeed,
			ETASeconds:      eta,
			Interfaces:      ifProgs,
			BlockMap:        cells,
		})
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	progDone := make(chan struct{})
	go func() {
		defer close(progDone)
		ticker := time.NewTicker(350 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				emitProgress()
			}
		}
	}()

	var wg sync.WaitGroup
	for _, rt := range runtimes {
		if rt.spec.Interface.LikelyMetered && budget.Mode == scheduler.BudgetPrimaryOnly && hasUnlimited {
			continue
		}
		for w := 0; w < cfg.MaxConnsPerIface; w++ {
			wg.Add(1)
			go func(rt *segIfaceState) {
				defer wg.Done()
				for {
					if runCtx.Err() != nil {
						return
					}
					idx, ok := popNextSegment(rt)
					if !ok {
						// If metered interface is gated waiting on tail, check if work remains before exiting.
						mu.Lock()
						rem := len(pendingQueue)
						hasErr := firstErr != nil
						mu.Unlock()
						if rem == 0 || hasErr {
							return
						}
						if rt.spec.Interface.LikelyMetered && budget.Mode == scheduler.BudgetTailRescue && hasUnlimited {
							select {
							case <-runCtx.Done():
								return
							case <-time.After(60 * time.Millisecond):
								continue
							}
						}
						return
					}

					rt.active.Add(1)
					seg := cfg.Segments[idx]
					segStart := time.Now()
					nBytes, segErr := fetchDecryptWriteSegment(runCtx, rt, seg, cfg.Headers, segDir, getKey, globalBucket)
					rt.active.Add(-1)

					if segErr != nil {
						requeueSegment(idx, rt)
						if runCtx.Err() != nil {
							return
						}
						setErr(segErr)
						cancelRun()
						return
					}

					rt.reserved.Add(-1024 * 1024)
					rt.downloaded.Add(nBytes)
					if rt.spec.Interface.LikelyMetered {
						meteredBytesUsed.Add(nBytes)
					}
					sessionBytes.Add(nBytes)

					dt := time.Since(segStart).Seconds()
					if dt > 0 {
						inst := float64(nBytes) / dt
						rt.ewmaMu.Lock()
						if rt.ewmaBps == 0 {
							rt.ewmaBps = inst
						} else {
							rt.ewmaBps = 0.3*inst + 0.7*rt.ewmaBps
						}
						rt.ewmaMu.Unlock()
					}

					segPath := filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin", idx))
					data, _ := os.ReadFile(segPath)
					crc := crc32.Checksum(data, castagnoliTable)
					if err := commitSegment(db, idx, int64(len(data)), crc, rt.id); err != nil {
						setErr(err)
						cancelRun()
						return
					}

					mu.Lock()
					segStates[idx] = "done"
					segSizes[idx] = int64(len(data))
					mu.Unlock()
					completedCount.Add(1)
				}
			}(rt)
		}
	}

	wg.Wait()
	cancelRun()
	<-progDone

	if firstErr != nil {
		return nil, firstErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Verify all segments completed and assemble into .nexora.part then atomically finalize.
	mu.Lock()
	for i := 0; i < totalSegs; i++ {
		if segStates[i] != "done" {
			mu.Unlock()
			return nil, fmt.Errorf("segment %d did not complete", i)
		}
	}
	mu.Unlock()

	partPath := filepath.Join(segDir, "assembled.part")
	totalOutBytes, sha, err := assembleSegments(partPath, initPath, segDir, totalSegs, cfg.InitSegment != nil, cfg.ComputeSHA256)
	if err != nil {
		return nil, err
	}

	if err := db.Close(); err == nil {
		dbClosed = true
	}
	finalPath, fileID, err := storage.FinalizeUnique(partPath, absOut)
	if err != nil {
		return nil, err
	}
	finished = true

	emitProgress()

	elapsed := time.Since(startTime)
	avgBps := 0.0
	if elapsed.Seconds() > 0 {
		avgBps = float64(sessionBytes.Load()) / elapsed.Seconds()
	}
	perBytes := make(map[string]int64, len(runtimes))
	perNames := make(map[string]string, len(runtimes))
	for _, rt := range runtimes {
		perBytes[rt.id] = rt.downloaded.Load()
		perNames[rt.id] = rt.spec.Interface.FriendlyName
	}

	return &SegmentRunResult{
		FinalPath: finalPath, FileID: fileID,
		TotalSegments:     totalSegs,
		ResumedSegments:   resumedSegs,
		TotalBytes:        totalOutBytes,
		ResumedBytes:      resumedBytes,
		Elapsed:           elapsed,
		AverageBps:        avgBps,
		SHA256:            sha,
		PerInterfaceBytes: perBytes,
		PerInterfaceNames: perNames,
	}, nil
}

func fetchDecryptWriteSegment(
	ctx context.Context,
	rt *segIfaceState,
	seg MediaSegment,
	headers map[string]string,
	segDir string,
	getKey func(context.Context, *http.Client, string) ([]byte, error),
	globalBucket *scheduler.TokenBucket,
) (int64, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, seg.URL, nil)
		if err != nil {
			return 0, err
		}
		applyHeaders(req, headers)
		req.Header.Set("Accept-Encoding", "identity")
		if seg.ByteLength > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", seg.ByteStart, seg.ByteStart+seg.ByteLength-1))
		}
		resp, err := rt.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("segment %d HTTP %d", seg.Index, resp.StatusCode)
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
				return 0, fmt.Errorf("%w: segment HTTP %d", engine.ErrLinkExpired, resp.StatusCode)
			}
			continue
		}

		lr := scheduler.NewLimitedReader(ctx, resp.Body, rt.bucket, globalBucket)
		raw, readErr := readSegment(resp, lr, seg, 128<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		payload := raw
		if strings.EqualFold(seg.KeyMethod, "AES-128") && seg.KeyURI != "" {
			key, kErr := getKey(ctx, rt.client, seg.KeyURI)
			if kErr != nil {
				return 0, kErr
			}
			dec, dErr := DecryptAES128CBC(raw, key, seg.IV)
			if dErr != nil {
				return 0, fmt.Errorf("decrypt segment %d: %w", seg.Index, dErr)
			}
			payload = dec
		}

		tmpPath := filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin.tmp", seg.Index))
		dstPath := filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin", seg.Index))
		if err := writeSyncAtomic(tmpPath, dstPath, payload); err != nil {
			return 0, err
		}
		return int64(len(payload)), nil
	}
	return 0, lastErr
}

func readSegment(resp *http.Response, body io.Reader, seg MediaSegment, limit int64) ([]byte, error) {
	expected := resp.ContentLength
	if seg.ByteLength < 0 || seg.ByteStart < 0 {
		return nil, fmt.Errorf("invalid segment bounds")
	}
	if seg.ByteLength > 0 {
		start, end, total, err := engine.ParseContentRange(resp.Header.Get("Content-Range"))
		if resp.StatusCode != http.StatusPartialContent || err != nil || start != seg.ByteStart || end < start || end >= total || end-start != seg.ByteLength-1 {
			return nil, fmt.Errorf("invalid segment Content-Range %q (HTTP %d)", resp.Header.Get("Content-Range"), resp.StatusCode)
		}
		if expected >= 0 && expected != seg.ByteLength {
			return nil, fmt.Errorf("segment Content-Length mismatch")
		}
		expected = seg.ByteLength
	} else if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected segment status %d", resp.StatusCode)
	}
	if expected > limit {
		return nil, fmt.Errorf("segment exceeds size limit")
	}
	if expected >= 0 {
		limit = expected
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit || expected >= 0 && int64(len(data)) != expected {
		return nil, fmt.Errorf("segment body length mismatch: %d bytes", len(data))
	}
	return data, nil
}

func downloadInitSegment(ctx context.Context, client *http.Client, seg *MediaSegment, headers map[string]string, dstPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, seg.URL, nil)
	if err != nil {
		return err
	}
	applyHeaders(req, headers)
	req.Header.Set("Accept-Encoding", "identity")
	if seg.ByteLength > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", seg.ByteStart, seg.ByteStart+seg.ByteLength-1))
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := readSegment(resp, resp.Body, *seg, 16<<20)
	if err != nil {
		return err
	}
	return writeSyncAtomic(dstPath+".tmp", dstPath, data)
}

func writeSyncAtomic(tmpPath, dstPath string, data []byte) error {
	f, err := os.OpenFile(storage.NormalizeLongPath(tmpPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	sErr := f.Sync()
	cErr := f.Close()
	if wErr != nil {
		_ = os.Remove(tmpPath)
		return wErr
	}
	if sErr != nil {
		_ = os.Remove(tmpPath)
		return sErr
	}
	if cErr != nil {
		_ = os.Remove(tmpPath)
		return cErr
	}
	return os.Rename(storage.NormalizeLongPath(tmpPath), storage.NormalizeLongPath(dstPath))
}

func assembleSegments(partPath, initPath, segDir string, totalSegs int, hasInit, computeSHA bool) (int64, string, error) {
	f, err := os.OpenFile(storage.NormalizeLongPath(partPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	var total int64

	appendFile := func(p string) error {
		src, err := os.Open(storage.NormalizeLongPath(p))
		if err != nil {
			return err
		}
		defer src.Close()
		var n int64
		if computeSHA {
			n, err = io.Copy(io.MultiWriter(f, h), src)
		} else {
			n, err = io.Copy(f, src)
		}
		total += n
		return err
	}

	if hasInit {
		if err := appendFile(initPath); err != nil {
			_ = f.Close()
			return 0, "", fmt.Errorf("assemble init segment: %w", err)
		}
	}
	for i := 0; i < totalSegs; i++ {
		if err := appendFile(filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin", i))); err != nil {
			_ = f.Close()
			return 0, "", fmt.Errorf("assemble segment %d: %w", i, err)
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, "", err
	}
	if err := f.Close(); err != nil {
		return 0, "", err
	}
	var sum string
	if computeSHA {
		sum = hex.EncodeToString(h.Sum(nil))
	}
	return total, sum, nil
}

func openSegmentJournal(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", storage.NormalizeLongPath(dbPath))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	stmts := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`PRAGMA busy_timeout=5000;`,
		`CREATE TABLE IF NOT EXISTS completed_segments (
			seg_index INTEGER PRIMARY KEY,
			size_bytes INTEGER NOT NULL,
			crc32c INTEGER NOT NULL,
			iface_id TEXT NOT NULL
		);`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("init segment journal: %w", err)
		}
	}
	return db, nil
}

func verifyJournaledSegments(db *sql.DB, segDir string, totalSegs int) (map[int]int64, map[int]string, int, int64) {
	done := make(map[int]int64)
	owners := make(map[int]string)
	rows, err := db.Query(`SELECT seg_index, size_bytes, crc32c, iface_id FROM completed_segments ORDER BY seg_index ASC;`)
	if err != nil {
		return done, owners, 0, 0
	}
	defer rows.Close()

	var invalid []int
	var resumedBytes int64
	for rows.Next() {
		var idx int
		var sz int64
		var wantCRC uint32
		var ifID string
		if err := rows.Scan(&idx, &sz, &wantCRC, &ifID); err != nil {
			continue
		}
		if idx < 0 || idx >= totalSegs {
			invalid = append(invalid, idx)
			continue
		}
		data, rErr := os.ReadFile(filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin", idx)))
		if rErr != nil || int64(len(data)) != sz || crc32.Checksum(data, castagnoliTable) != wantCRC {
			invalid = append(invalid, idx)
			continue
		}
		done[idx] = sz
		owners[idx] = ifID
		resumedBytes += sz
	}

	for _, bad := range invalid {
		_, _ = db.Exec(`DELETE FROM completed_segments WHERE seg_index = ?;`, bad)
	}
	return done, owners, len(done), resumedBytes
}

func commitSegment(db *sql.DB, idx int, sizeBytes int64, crc uint32, ifaceID string) error {
	_, err := db.Exec(`
INSERT INTO completed_segments (seg_index, size_bytes, crc32c, iface_id)
VALUES (?, ?, ?, ?)
ON CONFLICT(seg_index) DO UPDATE SET
	size_bytes = excluded.size_bytes,
	crc32c = excluded.crc32c,
	iface_id = excluded.iface_id;`, idx, sizeBytes, crc, ifaceID)
	return err
}
