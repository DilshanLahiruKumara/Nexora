package scheduler

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

const (
	DefaultSlidingWindowBytes int64 = 256 * 1024 * 1024 // 256 MiB NTFS-safe moving window
	leaseTargetSeconds              = 4.0
	maxLeaseCapBytes          int64 = 32 * 1024 * 1024
	defaultStallDuration            = 4 * time.Second
	defaultStallSpeedBps            = 16 * 1024 // 16 KiB/s
)

// ChooseBlockSize selects an adaptive block size (1–16 MiB) for totalSize.
func ChooseBlockSize(totalSize int64) int64 {
	const mib = 1024 * 1024
	switch {
	case totalSize <= 0 || totalSize < 64*mib:
		return 1 * mib
	case totalSize < 1024*mib:
		return 4 * mib
	case totalSize < 16*1024*mib:
		return 8 * mib
	default:
		return 16 * mib
	}
}

// InterfaceConfig defines a participating network interface's scheduler policy.
type InterfaceConfig struct {
	ID       string
	Name     string
	Metered  bool
	CapBytes int64 // 0 = unlimited
	Enabled  bool
}

// Config configures a download Scheduler instance.
type Config struct {
	TotalSize          int64
	BlockSize          int64
	SlidingWindowBytes int64
	CompletedBlocks    []int64
	Interfaces         []InterfaceConfig
	Budget             BoostBudgetPolicy
	StallDuration      time.Duration
	StallSpeedBps      float64
	NowFunc            func() time.Time
}

// Lease represents a time-sized byte range assigned to one worker on one
// interface, fenced by a monotonically increasing Generation number.
type Lease struct {
	ID             uint64
	Generation     uint64
	IfaceID        string
	StartBlock     int64
	EndBlock       int64 // inclusive
	NextBlock      int64
	BlockSize      int64
	TotalSize      int64
	ReservedBytes  int64
	CreatedAt      time.Time
	LastProgressAt time.Time
	StolenFrom     uint64
	IsDuplicate    bool
}

// BlockRange returns the exact byte [start, end) range of blockIdx.
func (l *Lease) BlockRange(blockIdx int64) (int64, int64) {
	start := blockIdx * l.BlockSize
	end := start + l.BlockSize
	if end > l.TotalSize {
		end = l.TotalSize
	}
	return start, end
}

// InterfaceStats captures live per-interface scheduling & throughput metrics.
type InterfaceStats struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Metered         bool    `json:"metered"`
	Enabled         bool    `json:"enabled"`
	CapBytes        int64   `json:"cap_bytes"`
	DownloadedBytes int64   `json:"downloaded_bytes"`
	ReservedBytes   int64   `json:"reserved_bytes"`
	EWMABps         float64 `json:"ewma_bps"`
	ActiveLeases    int     `json:"active_leases"`
	Steals          int64   `json:"steals"`
	CapExhausted    bool    `json:"cap_exhausted"`
}

// Snapshot summarizes global scheduler progress and per-interface stats.
type Snapshot struct {
	TotalSize       int64            `json:"total_size"`
	CompletedBytes  int64            `json:"completed_bytes"`
	CompletedBlocks int64            `json:"completed_blocks"`
	TotalBlocks     int64            `json:"total_blocks"`
	FrontierOffset  int64            `json:"frontier_offset"`
	WindowEndOffset int64            `json:"window_end_offset"`
	TotalSteals     int64            `json:"total_steals"`
	Interfaces      []InterfaceStats `json:"interfaces"`
}

type blockSlot struct {
	completed      bool
	stolen         bool
	ownerIfaceID   string
	primaryLeaseID uint64
	dupLeaseIDs    []uint64
}

type ifaceState struct {
	cfg             InterfaceConfig
	downloadedBytes int64
	reservedBytes   int64
	ewmaBps         float64
	activeLeases    int
	steals          int64
}

func (is *ifaceState) remainingCap() int64 {
	if is.cfg.CapBytes <= 0 {
		return math.MaxInt64
	}
	rem := is.cfg.CapBytes - is.downloadedBytes - is.reservedBytes
	if rem < 0 {
		return 0
	}
	return rem
}

func (is *ifaceState) isCappedOrMetered() bool {
	return is.cfg.Metered || is.cfg.CapBytes > 0
}

// Scheduler coordinates dynamic time-sized leases, 256 MiB sliding-window
// boundaries, generation fencing, reservation-based caps, and upper-half tail
// stealing across interfaces.
type Scheduler struct {
	mu                 sync.Mutex
	totalSize          int64
	blockSize          int64
	totalBlocks        int64
	slidingWindowBytes int64
	budget             BoostBudgetPolicy
	stallDuration      time.Duration
	stallSpeedBps      float64
	nowFunc            func() time.Time

	blocks          []blockSlot
	completedBlocks int64
	completedBytes  int64
	frontierBlock   int64

	ifaces  map[string]*ifaceState
	leases  map[uint64]*Lease
	nextID  uint64
	nextGen uint64
	steals  int64
}

// New creates a Scheduler from cfg.
func New(cfg Config) (*Scheduler, error) {
	if cfg.TotalSize <= 0 {
		return nil, fmt.Errorf("scheduler: TotalSize must be > 0 (got %d)", cfg.TotalSize)
	}
	bs := cfg.BlockSize
	if bs <= 0 {
		bs = ChooseBlockSize(cfg.TotalSize)
	}
	win := cfg.SlidingWindowBytes
	if win <= 0 {
		win = DefaultSlidingWindowBytes
	}
	stallDur := cfg.StallDuration
	if stallDur <= 0 {
		stallDur = defaultStallDuration
	}
	stallSpeed := cfg.StallSpeedBps
	if stallSpeed <= 0 {
		stallSpeed = defaultStallSpeedBps
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	totalBlocks := (cfg.TotalSize + bs - 1) / bs
	s := &Scheduler{
		totalSize:          cfg.TotalSize,
		blockSize:          bs,
		totalBlocks:        totalBlocks,
		slidingWindowBytes: win,
		budget:             cfg.Budget.Normalize(),
		stallDuration:      stallDur,
		stallSpeedBps:      stallSpeed,
		nowFunc:            nowFn,
		blocks:             make([]blockSlot, totalBlocks),
		ifaces:             make(map[string]*ifaceState),
		leases:             make(map[uint64]*Lease),
	}

	for _, ic := range cfg.Interfaces {
		s.ifaces[ic.ID] = &ifaceState{cfg: s.applyBudgetToInterface(ic)}
	}

	for _, bIdx := range cfg.CompletedBlocks {
		if bIdx >= 0 && bIdx < totalBlocks && !s.blocks[bIdx].completed {
			s.blocks[bIdx].completed = true
			s.completedBlocks++
			s.completedBytes += s.blockLength(bIdx)
		}
	}
	s.advanceFrontier()
	return s, nil
}

func (s *Scheduler) blockLength(bIdx int64) int64 {
	start := bIdx * s.blockSize
	end := start + s.blockSize
	if end > s.totalSize {
		end = s.totalSize
	}
	return end - start
}

func (s *Scheduler) advanceFrontier() {
	for s.frontierBlock < s.totalBlocks && s.blocks[s.frontierBlock].completed {
		s.frontierBlock++
	}
}

func (s *Scheduler) windowLimitBlock() int64 {
	frontierOffset := s.frontierBlock * s.blockSize
	maxOff := frontierOffset + s.slidingWindowBytes
	limit := (maxOff + s.blockSize - 1) / s.blockSize
	if limit <= s.frontierBlock {
		limit = s.frontierBlock + 1
	}
	if limit > s.totalBlocks {
		limit = s.totalBlocks
	}
	return limit
}

func (s *Scheduler) applyBudgetToInterface(ic InterfaceConfig) InterfaceConfig {
	if s.budget.Mode == BudgetTailRescue && ic.Metered && s.budget.MeteredCapBytes > 0 {
		if ic.CapBytes <= 0 || ic.CapBytes > s.budget.MeteredCapBytes {
			ic.CapBytes = s.budget.MeteredCapBytes
		}
	}
	return ic
}

// AddOrUpdateInterface registers or updates an interface's state/cap policy.
func (s *Scheduler) AddOrUpdateInterface(cfg InterfaceConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg = s.applyBudgetToInterface(cfg)
	if existing, ok := s.ifaces[cfg.ID]; ok {
		existing.cfg = cfg
		return
	}
	s.ifaces[cfg.ID] = &ifaceState{cfg: cfg}
}

// RevokeInterface disables ifaceID and revokes all its active leases, returning
// unfinished blocks to the unclaimed pool and freeing reserved cap bytes.
func (s *Scheduler) RevokeInterface(ifaceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if is, ok := s.ifaces[ifaceID]; ok {
		is.cfg.Enabled = false
	}
	var toRelease []uint64
	for id, l := range s.leases {
		if l.IfaceID == ifaceID {
			toRelease = append(toRelease, id)
		}
	}
	for _, id := range toRelease {
		s.releaseLeaseLocked(id)
	}
}

// IsDone reports whether every block in the file is completed.
func (s *Scheduler) IsDone() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.completedBlocks >= s.totalBlocks
}

// BlockSize returns the configured block size in bytes.
func (s *Scheduler) BlockSize() int64 {
	return s.blockSize
}

// AcquireLease issues a time-sized lease within the 256 MiB sliding window for
// ifaceID, or steals the upper half of a slow active lease when no unclaimed
// blocks remain (never stealing onto metered or capped interfaces).
func (s *Scheduler) AcquireLease(ifaceID string) (*Lease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.completedBlocks >= s.totalBlocks {
		return nil, false
	}
	is, ok := s.ifaces[ifaceID]
	if !ok || !is.cfg.Enabled {
		return nil, false
	}

	if is.cfg.Metered && !s.canMeteredParticipateLocked() {
		return nil, false
	}

	remCap := is.remainingCap()
	if remCap <= 0 {
		return nil, false
	}

	// Determine desired block count from EWMA throughput (target ~4s lease).
	desiredBytes := s.blockSize
	if is.ewmaBps > 0 {
		desiredBytes = int64(is.ewmaBps * leaseTargetSeconds)
		if desiredBytes < s.blockSize {
			desiredBytes = s.blockSize
		}
		if desiredBytes > maxLeaseCapBytes {
			desiredBytes = maxLeaseCapBytes
		}
	}
	desiredBlocks := desiredBytes / s.blockSize
	if desiredBlocks < 1 {
		desiredBlocks = 1
	}

	winLimit := s.windowLimitBlock()

	// 1. Try claiming contiguous unclaimed blocks inside the sliding window.
	startBlock := int64(-1)
	for b := s.frontierBlock; b < winLimit; b++ {
		if !s.blocks[b].completed && s.blocks[b].primaryLeaseID == 0 {
			startBlock = b
			break
		}
	}

	if startBlock >= 0 {
		endBlock := startBlock
		reserved := s.blockLength(startBlock)
		if reserved > remCap {
			// Cap cannot fit even one block cleanly unless it's the final small block.
			return nil, false
		}
		for count := int64(1); count < desiredBlocks; count++ {
			nextB := startBlock + count
			if nextB >= winLimit {
				break
			}
			if s.blocks[nextB].completed || s.blocks[nextB].primaryLeaseID != 0 {
				break
			}
			bLen := s.blockLength(nextB)
			if reserved+bLen > remCap {
				break
			}
			endBlock = nextB
			reserved += bLen
		}

		now := s.nowFunc()
		s.nextID++
		s.nextGen++
		lease := &Lease{
			ID:             s.nextID,
			Generation:     s.nextGen,
			IfaceID:        ifaceID,
			StartBlock:     startBlock,
			EndBlock:       endBlock,
			NextBlock:      startBlock,
			BlockSize:      s.blockSize,
			TotalSize:      s.totalSize,
			ReservedBytes:  reserved,
			CreatedAt:      now,
			LastProgressAt: now,
		}
		s.leases[lease.ID] = lease
		for b := startBlock; b <= endBlock; b++ {
			s.blocks[b].primaryLeaseID = lease.ID
		}
		is.reservedBytes += reserved
		is.activeLeases++
		return cloneLease(lease), true
	}

	// 2. No unclaimed blocks in window -> tail stealing / stalled duplication.
	// HARD RULE: Never steal or duplicate onto metered or capped interfaces.
	if is.isCappedOrMetered() {
		return nil, false
	}

	return s.tryStealOrDuplicateLocked(ifaceID, is)
}

func (s *Scheduler) tryStealOrDuplicateLocked(thiefID string, thief *ifaceState) (*Lease, bool) {
	now := s.nowFunc()

	type candidate struct {
		lease         *Lease
		etaSec        float64
		firstUnfin    int64
		unfinishedCnt int64
		victimIface   *ifaceState
	}

	var best *candidate
	for _, l := range s.leases {
		if l.IfaceID == thiefID || l.IsDuplicate {
			continue
		}
		firstUnfin := int64(-1)
		unfinCnt := int64(0)
		for b := l.StartBlock; b <= l.EndBlock; b++ {
			if !s.blocks[b].completed {
				if firstUnfin < 0 {
					firstUnfin = b
				}
				unfinCnt++
			}
		}
		if unfinCnt == 0 {
			continue
		}
		vIface := s.ifaces[l.IfaceID]
		speed := 64 * 1024.0
		if vIface != nil && vIface.ewmaBps > speed {
			speed = vIface.ewmaBps
		} else if vIface != nil && vIface.ewmaBps > 0 {
			speed = vIface.ewmaBps
		}
		if speed < 1024 {
			speed = 1024
		}
		eta := float64(unfinCnt*s.blockSize) / speed
		if best == nil || eta > best.etaSec {
			best = &candidate{
				lease:         l,
				etaSec:        eta,
				firstUnfin:    firstUnfin,
				unfinishedCnt: unfinCnt,
				victimIface:   vIface,
			}
		}
	}

	if best == nil {
		return nil, false
	}

	// Upper-half split steal when >= 2 unfinished blocks remain in the slowest lease.
	if best.unfinishedCnt >= 2 {
		splitStart := best.firstUnfin + (best.unfinishedCnt / 2)
		oldEnd := best.lease.EndBlock
		if splitStart <= best.firstUnfin || splitStart > oldEnd {
			return nil, false
		}

		stolenBytes := int64(0)
		for b := splitStart; b <= oldEnd; b++ {
			if !s.blocks[b].completed {
				stolenBytes += s.blockLength(b)
			}
		}

		// Shrink victim's EndBlock; blocks [splitStart..oldEnd] move to newLease's
		// primaryLeaseID so any late write from victim for >= splitStart is fenced out,
		// while victim can still finish its remaining [StartBlock..splitStart-1] blocks.
		best.lease.EndBlock = splitStart - 1
		if best.victimIface != nil {
			best.victimIface.reservedBytes = clampNonNeg(best.victimIface.reservedBytes - stolenBytes)
		}
		best.lease.ReservedBytes = clampNonNeg(best.lease.ReservedBytes - stolenBytes)

		s.nextID++
		s.nextGen++
		newLease := &Lease{
			ID:             s.nextID,
			Generation:     s.nextGen,
			IfaceID:        thiefID,
			StartBlock:     splitStart,
			EndBlock:       oldEnd,
			NextBlock:      splitStart,
			BlockSize:      s.blockSize,
			TotalSize:      s.totalSize,
			ReservedBytes:  stolenBytes,
			CreatedAt:      now,
			LastProgressAt: now,
			StolenFrom:     best.lease.ID,
		}
		s.leases[newLease.ID] = newLease
		for b := splitStart; b <= oldEnd; b++ {
			s.blocks[b].primaryLeaseID = newLease.ID
			s.blocks[b].stolen = true
		}
		thief.reservedBytes += stolenBytes
		thief.activeLeases++
		thief.steals++
		s.steals++
		return cloneLease(newLease), true
	}

	// Single unfinished block: allow speculative duplication ONLY if genuinely stalled
	// and not already duplicated.
	b := best.firstUnfin
	if len(s.blocks[b].dupLeaseIDs) > 0 {
		return nil, false
	}
	vSpeed := 0.0
	if best.victimIface != nil {
		vSpeed = best.victimIface.ewmaBps
	}
	if now.Sub(best.lease.LastProgressAt) < s.stallDuration && (vSpeed == 0 || vSpeed >= s.stallSpeedBps) {
		return nil, false
	}
	if now.Sub(best.lease.LastProgressAt) < s.stallDuration {
		return nil, false
	}

	s.nextID++
	s.nextGen++
	dup := &Lease{
		ID:             s.nextID,
		Generation:     s.nextGen,
		IfaceID:        thiefID,
		StartBlock:     b,
		EndBlock:       b,
		NextBlock:      b,
		BlockSize:      s.blockSize,
		TotalSize:      s.totalSize,
		ReservedBytes:  0, // Duplicate does not double-count cap reservation; thief is uncapped anyway.
		CreatedAt:      now,
		LastProgressAt: now,
		StolenFrom:     best.lease.ID,
		IsDuplicate:    true,
	}
	s.leases[dup.ID] = dup
	s.blocks[b].dupLeaseIDs = append(s.blocks[b].dupLeaseIDs, dup.ID)
	s.blocks[b].stolen = true
	thief.activeLeases++
	thief.steals++
	s.steals++
	return cloneLease(dup), true
}

// RefreshLease checks whether leaseID still owns generation and returns its
// latest EndBlock (which may have been shrunk by tail stealing).
func (s *Scheduler) RefreshLease(leaseID, generation uint64) (endBlock int64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, exists := s.leases[leaseID]
	if !exists || l.Generation != generation {
		return 0, false
	}
	return l.EndBlock, true
}

// ValidateLeaseWrite verifies generation fencing and range ownership before
// accepting a completed block write.
func (s *Scheduler) ValidateLeaseWrite(leaseID, generation uint64, blockIdx int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validateLeaseWriteLocked(leaseID, generation, blockIdx)
}

func (s *Scheduler) validateLeaseWriteLocked(leaseID, generation uint64, blockIdx int64) bool {
	if blockIdx < 0 || blockIdx >= s.totalBlocks {
		return false
	}
	slot := s.blocks[blockIdx]
	if slot.completed {
		return false
	}
	l, ok := s.leases[leaseID]
	if !ok || l.Generation != generation {
		return false
	}
	if blockIdx < l.StartBlock || blockIdx > l.EndBlock {
		return false
	}
	if !l.IsDuplicate && slot.primaryLeaseID != leaseID {
		return false
	}
	return true
}

// RecordProgress updates EWMA throughput and lease liveness timestamps.
func (s *Scheduler) RecordProgress(leaseID, generation uint64, bytesDelta int64, instantBps float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[leaseID]
	if !ok || l.Generation != generation {
		return
	}
	if bytesDelta > 0 {
		l.LastProgressAt = s.nowFunc()
	}
	if is, exists := s.ifaces[l.IfaceID]; exists && instantBps > 0 {
		if is.ewmaBps == 0 {
			is.ewmaBps = instantBps
		} else {
			is.ewmaBps = 0.3*instantBps + 0.7*is.ewmaBps
		}
	}
}

// CompleteBlock marks blockIdx completed if leaseID+generation are still valid,
// transferring the block's byte count from reservedBytes to downloadedBytes.
func (s *Scheduler) CompleteBlock(leaseID, generation uint64, blockIdx int64, bytesWritten int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.completeBlockLocked(leaseID, generation, blockIdx, bytesWritten)
}

// WriteAndComplete holds the lease fence until the durable write finishes.
func (s *Scheduler) WriteAndComplete(leaseID, generation uint64, blockIdx, bytesWritten int64, write func() error) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validateLeaseWriteLocked(leaseID, generation, blockIdx) || bytesWritten != s.blockLength(blockIdx) {
		return false, nil
	}
	if err := write(); err != nil {
		return false, err
	}
	return s.completeBlockLocked(leaseID, generation, blockIdx, bytesWritten), nil
}

func (s *Scheduler) completeBlockLocked(leaseID, generation uint64, blockIdx int64, bytesWritten int64) bool {

	if !s.validateLeaseWriteLocked(leaseID, generation, blockIdx) {
		return false
	}
	expectedLen := s.blockLength(blockIdx)
	if bytesWritten != expectedLen {
		return false
	}

	l := s.leases[leaseID]
	s.blocks[blockIdx].completed = true
	s.blocks[blockIdx].ownerIfaceID = l.IfaceID
	s.completedBlocks++
	s.completedBytes += expectedLen
	s.advanceFrontier()

	if l.NextBlock <= blockIdx {
		l.NextBlock = blockIdx + 1
	}
	l.LastProgressAt = s.nowFunc()

	if !l.IsDuplicate {
		l.ReservedBytes = clampNonNeg(l.ReservedBytes - expectedLen)
	}
	if is, ok := s.ifaces[l.IfaceID]; ok {
		if !l.IsDuplicate {
			is.reservedBytes = clampNonNeg(is.reservedBytes - expectedLen)
		}
		is.downloadedBytes += expectedLen
	}

	// If block was duplicated, release reserved bytes on primary lease if different.
	if l.IsDuplicate && s.blocks[blockIdx].primaryLeaseID != 0 {
		if prim, ok := s.leases[s.blocks[blockIdx].primaryLeaseID]; ok {
			prim.ReservedBytes = clampNonNeg(prim.ReservedBytes - expectedLen)
			if pIface, ok := s.ifaces[prim.IfaceID]; ok {
				pIface.reservedBytes = clampNonNeg(pIface.reservedBytes - expectedLen)
			}
		}
	}

	return true
}

// ReleaseLease releases a finished or aborted lease, returning all uncompleted
// blocks and reserved cap bytes.
func (s *Scheduler) ReleaseLease(leaseID uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseLeaseLocked(leaseID)
}

func (s *Scheduler) releaseLeaseLocked(leaseID uint64) {
	l, ok := s.leases[leaseID]
	if !ok {
		return
	}
	delete(s.leases, leaseID)

	for b := l.StartBlock; b <= l.EndBlock; b++ {
		if s.blocks[b].primaryLeaseID == leaseID {
			s.blocks[b].primaryLeaseID = 0
		}
		if len(s.blocks[b].dupLeaseIDs) > 0 {
			filtered := s.blocks[b].dupLeaseIDs[:0]
			for _, id := range s.blocks[b].dupLeaseIDs {
				if id != leaseID {
					filtered = append(filtered, id)
				}
			}
			s.blocks[b].dupLeaseIDs = filtered
		}
	}

	if is, exists := s.ifaces[l.IfaceID]; exists {
		is.reservedBytes = clampNonNeg(is.reservedBytes - l.ReservedBytes)
		if is.activeLeases > 0 {
			is.activeLeases--
		}
	}
	l.ReservedBytes = 0
}

// Stats returns a thread-safe snapshot of scheduler progress.
func (s *Scheduler) Stats() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	frontierOff := s.frontierBlock * s.blockSize
	if frontierOff > s.totalSize {
		frontierOff = s.totalSize
	}
	winEndOff := s.windowLimitBlock() * s.blockSize
	if winEndOff > s.totalSize {
		winEndOff = s.totalSize
	}

	ifStats := make([]InterfaceStats, 0, len(s.ifaces))
	for _, is := range s.ifaces {
		capExhausted := is.cfg.CapBytes > 0 && is.remainingCap() == 0
		ifStats = append(ifStats, InterfaceStats{
			ID:              is.cfg.ID,
			Name:            is.cfg.Name,
			Metered:         is.cfg.Metered,
			Enabled:         is.cfg.Enabled,
			CapBytes:        is.cfg.CapBytes,
			DownloadedBytes: is.downloadedBytes,
			ReservedBytes:   is.reservedBytes,
			EWMABps:         is.ewmaBps,
			ActiveLeases:    is.activeLeases,
			Steals:          is.steals,
			CapExhausted:    capExhausted,
		})
	}
	sort.Slice(ifStats, func(i, j int) bool {
		return ifStats[i].Name < ifStats[j].Name
	})

	return Snapshot{
		TotalSize:       s.totalSize,
		CompletedBytes:  s.completedBytes,
		CompletedBlocks: s.completedBlocks,
		TotalBlocks:     s.totalBlocks,
		FrontierOffset:  frontierOff,
		WindowEndOffset: winEndOff,
		TotalSteals:     s.steals,
		Interfaces:      ifStats,
	}
}

// CanParticipate reports whether ifaceID is currently permitted to acquire
// leases under BoostBudgetPolicy and its cap state.
func (s *Scheduler) CanParticipate(ifaceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	is, ok := s.ifaces[ifaceID]
	if !ok || !is.cfg.Enabled || is.remainingCap() <= 0 {
		return false
	}
	if is.cfg.Metered && !s.canMeteredParticipateLocked() {
		return false
	}
	return true
}

func (s *Scheduler) canMeteredParticipateLocked() bool {
	switch s.budget.Mode {
	case BudgetPrimaryOnly:
		return false
	case BudgetTailRescue:
		if !s.hasEnabledPrimaryLocked() {
			return true
		}
		if s.totalSize > 0 && float64(s.completedBytes)/float64(s.totalSize) >= s.budget.TailThresholdPct {
			return true
		}
		if s.budget.AllowStallRescue {
			now := s.nowFunc()
			for _, l := range s.leases {
				if pIface, ok := s.ifaces[l.IfaceID]; ok && !pIface.cfg.Metered {
					if now.Sub(l.LastProgressAt) >= s.stallDuration {
						return true
					}
				}
			}
		}
		return false
	default:
		return true
	}
}

func (s *Scheduler) hasEnabledPrimaryLocked() bool {
	for _, is := range s.ifaces {
		if !is.cfg.Metered && is.cfg.Enabled && is.remainingCap() > 0 {
			return true
		}
	}
	return false
}

// BlockMap returns a live per-interface X-Ray block grid coalesced to at most
// maxBins cells (preserving active, stolen, done, and pending states).
func (s *Scheduler) BlockMap(maxBins int) []XRayCell {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.totalBlocks == 0 {
		return nil
	}
	if maxBins <= 0 || int64(maxBins) >= s.totalBlocks {
		out := make([]XRayCell, s.totalBlocks)
		for b := int64(0); b < s.totalBlocks; b++ {
			start := b * s.blockSize
			end := start + s.blockSize
			if end > s.totalSize {
				end = s.totalSize
			}
			state, ifaceID := s.blockCellStateLocked(b)
			out[b] = XRayCell{
				Index:       int(b),
				State:       state,
				IfaceID:     ifaceID,
				StartOffset: start,
				EndOffset:   end,
			}
		}
		return out
	}

	out := make([]XRayCell, maxBins)
	for bin := 0; bin < maxBins; bin++ {
		bStart := (int64(bin) * s.totalBlocks) / int64(maxBins)
		bEnd := (int64(bin+1) * s.totalBlocks) / int64(maxBins)
		if bEnd <= bStart {
			bEnd = bStart + 1
		}
		if bEnd > s.totalBlocks {
			bEnd = s.totalBlocks
		}

		startOff := bStart * s.blockSize
		endOff := bEnd * s.blockSize
		if endOff > s.totalSize {
			endOff = s.totalSize
		}

		var hasActive, hasPending, hasStolen, allDone bool
		allDone = true
		ifaceCounts := make(map[string]int)
		var activeIface string

		for b := bStart; b < bEnd; b++ {
			st, id := s.blockCellStateLocked(b)
			switch st {
			case "active":
				hasActive = true
				allDone = false
				if activeIface == "" {
					activeIface = id
				}
			case "stolen":
				hasStolen = true
				if id != "" {
					ifaceCounts[id]++
				}
			case "done":
				if id != "" {
					ifaceCounts[id]++
				}
			default:
				allDone = false
				hasPending = true
			}
		}

		cellState := "pending"
		cellIface := ""
		switch {
		case hasActive:
			cellState = "active"
			cellIface = activeIface
		case allDone && hasStolen:
			cellState = "stolen"
			cellIface = topIface(ifaceCounts)
		case allDone:
			cellState = "done"
			cellIface = topIface(ifaceCounts)
		case hasStolen:
			cellState = "stolen"
			cellIface = topIface(ifaceCounts)
		case hasPending && len(ifaceCounts) > 0:
			// Partially done bin: surface as active/in-progress with dominant completed owner
			cellState = "active"
			cellIface = topIface(ifaceCounts)
		}

		out[bin] = XRayCell{
			Index:       bin,
			State:       cellState,
			IfaceID:     cellIface,
			StartOffset: startOff,
			EndOffset:   endOff,
		}
	}
	return out
}

func (s *Scheduler) blockCellStateLocked(b int64) (state string, ifaceID string) {
	slot := s.blocks[b]
	if slot.completed {
		if slot.stolen {
			return "stolen", slot.ownerIfaceID
		}
		return "done", slot.ownerIfaceID
	}
	if slot.primaryLeaseID != 0 {
		if l, ok := s.leases[slot.primaryLeaseID]; ok {
			return "active", l.IfaceID
		}
	}
	if len(slot.dupLeaseIDs) > 0 {
		if l, ok := s.leases[slot.dupLeaseIDs[0]]; ok {
			return "active", l.IfaceID
		}
	}
	return "pending", ""
}

func topIface(counts map[string]int) string {
	bestID := ""
	bestCnt := 0
	for id, c := range counts {
		if c > bestCnt || (c == bestCnt && id < bestID) {
			bestID = id
			bestCnt = c
		}
	}
	return bestID
}

func cloneLease(l *Lease) *Lease {
	c := *l
	return &c
}

func clampNonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
