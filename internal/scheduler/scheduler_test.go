package scheduler

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"time"
)

func TestSlidingWindowBoundaryEnforcement(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 512 * 1024 * 1024 // 512 MiB
	const windowSize = 256 * 1024 * 1024

	s, err := New(Config{
		TotalSize:          totalSize,
		BlockSize:          blockSize,
		SlidingWindowBytes: windowSize,
		Interfaces: []InterfaceConfig{
			{ID: "eth", Name: "Ethernet", Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	// Exhaust all leases inside the initial 256 MiB window without completing block 0.
	var leased []*Lease
	for {
		l, ok := s.AcquireLease("eth")
		if !ok {
			break
		}
		if l.EndBlock*blockSize >= windowSize {
			t.Fatalf("lease exceeded 256 MiB sliding window: EndBlock=%d", l.EndBlock)
		}
		leased = append(leased, l)
	}
	if len(leased) != 256 {
		t.Fatalf("expected 256 1 MiB leases inside window, got %d", len(leased))
	}

	// Completing block 0 must advance the frontier by 1 MiB and unlock block 256.
	if !s.CompleteBlock(leased[0].ID, leased[0].Generation, 0, blockSize) {
		t.Fatalf("expected CompleteBlock(0) to succeed")
	}
	s.ReleaseLease(leased[0].ID)

	next, ok := s.AcquireLease("eth")
	if !ok {
		t.Fatalf("expected block 256 to unlock after frontier moved")
	}
	if next.StartBlock != 256 {
		t.Fatalf("expected StartBlock=256, got %d", next.StartBlock)
	}
}

func TestDynamicTimeSizedLeaseAndGenerationFencing(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 64 * 1024 * 1024

	s, err := New(Config{
		TotalSize: totalSize,
		BlockSize: blockSize,
		Interfaces: []InterfaceConfig{
			{ID: "fast", Name: "Ethernet", Enabled: true},
			{ID: "slow", Name: "USB Tether", Metered: true, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	// Cold start yields 1 block.
	l0, ok := s.AcquireLease("fast")
	if !ok || l0.EndBlock-l0.StartBlock+1 != 1 {
		t.Fatalf("expected 1 block on cold start, got %+v (ok=%v)", l0, ok)
	}
	// Report 4 MB/s -> ~4s lease should target 16 MiB (16 blocks).
	s.RecordProgress(l0.ID, l0.Generation, blockSize, 4*1024*1024)
	s.CompleteBlock(l0.ID, l0.Generation, l0.StartBlock, blockSize)
	s.ReleaseLease(l0.ID)

	lFast, ok := s.AcquireLease("fast")
	if !ok {
		t.Fatalf("expected fast lease")
	}
	if gotBlocks := lFast.EndBlock - lFast.StartBlock + 1; gotBlocks != 16 {
		t.Fatalf("expected 16-block (4s * 4MB/s) time-sized lease, got %d", gotBlocks)
	}

	// Test generation fencing: stale generation must be rejected.
	if s.ValidateLeaseWrite(lFast.ID, lFast.Generation-1, lFast.StartBlock) {
		t.Fatalf("stale generation write must be rejected")
	}
	if s.CompleteBlock(lFast.ID, lFast.Generation+99, lFast.StartBlock, blockSize) {
		t.Fatalf("wrong generation CompleteBlock must fail")
	}
}

func TestUpperHalfTailStealingAndMeteredProtection(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 8 * 1024 * 1024

	now := time.Unix(1700000000, 0)
	s, err := New(Config{
		TotalSize: totalSize,
		BlockSize: blockSize,
		Interfaces: []InterfaceConfig{
			{ID: "slow", Name: "4G", Metered: true, Enabled: true},
			{ID: "fast", Name: "Fiber", Metered: false, Enabled: true},
			{ID: "capped", Name: "CappedWiFi", CapBytes: 4 * blockSize, Enabled: true},
		},
		NowFunc: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	// Give "slow" an 8-block lease by seeding its EWMA to 2 MiB/s (4s = 8 MiB).
	s.mu.Lock()
	s.ifaces["slow"].ewmaBps = 2 * 1024 * 1024
	s.mu.Unlock()

	slowLease, ok := s.AcquireLease("slow")
	if !ok || slowLease.StartBlock != 0 || slowLease.EndBlock != 7 {
		t.Fatalf("expected slowLease [0..7], got %+v (ok=%v)", slowLease, ok)
	}

	// Complete block 0 on slowLease.
	if !s.CompleteBlock(slowLease.ID, slowLease.Generation, 0, blockSize) {
		t.Fatalf("CompleteBlock(0) failed")
	}

	// Capped or metered interfaces MUST NEVER steal!
	if _, ok := s.AcquireLease("capped"); ok {
		t.Fatalf("capped interface must NEVER be allowed to tail-steal")
	}

	// Unlimited "fast" interface steals upper half of remaining [1..7] -> [4..7].
	stolen, ok := s.AcquireLease("fast")
	if !ok {
		t.Fatalf("expected unlimited fast interface to steal upper half")
	}
	if stolen.StartBlock != 4 || stolen.EndBlock != 7 {
		t.Fatalf("expected stolen range [4..7], got [%d..%d]", stolen.StartBlock, stolen.EndBlock)
	}

	// Victim is fenced out of stolen block 4, while retaining blocks [1..3] with its generation.
	if s.ValidateLeaseWrite(slowLease.ID, slowLease.Generation, 4) {
		t.Fatalf("victim must be fenced out of stolen block 4 after steal")
	}
	if !s.ValidateLeaseWrite(slowLease.ID, slowLease.Generation, 1) {
		t.Fatalf("victim must still be allowed to finish its remaining lower-half block 1")
	}
	newEnd, ok := s.RefreshLease(slowLease.ID, slowLease.Generation)
	if !ok || newEnd != 3 {
		t.Fatalf("expected slowLease EndBlock=3, got end=%d ok=%v", newEnd, ok)
	}
}

func TestStalledSingleBlockDuplicationNeverOnMetered(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 1 * 1024 * 1024

	now := time.Unix(1700000000, 0)
	s, err := New(Config{
		TotalSize:     totalSize,
		BlockSize:     blockSize,
		StallDuration: 4 * time.Second,
		Interfaces: []InterfaceConfig{
			{ID: "eth1", Name: "Eth1", Enabled: true},
			{ID: "metered", Name: "iPhone", Metered: true, Enabled: true},
			{ID: "eth2", Name: "Eth2", Enabled: true},
		},
		NowFunc: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	l1, ok := s.AcquireLease("eth1")
	if !ok {
		t.Fatalf("expected initial lease")
	}

	// Before stall duration, eth2 cannot duplicate.
	if _, ok := s.AcquireLease("eth2"); ok {
		t.Fatalf("must not duplicate before stall duration")
	}

	// Advance past stall duration.
	now = now.Add(5 * time.Second)
	// Metered interface must still NEVER duplicate!
	if _, ok := s.AcquireLease("metered"); ok {
		t.Fatalf("metered interface must NEVER duplicate stalled block")
	}

	// Unlimited eth2 duplicates stalled single block.
	dup, ok := s.AcquireLease("eth2")
	if !ok || !dup.IsDuplicate || dup.StartBlock != 0 {
		t.Fatalf("expected duplicate lease on block 0, got %+v (ok=%v)", dup, ok)
	}

	// First finisher wins; second finisher is rejected.
	if !s.CompleteBlock(dup.ID, dup.Generation, 0, blockSize) {
		t.Fatalf("expected duplicate finisher to succeed")
	}
	if s.CompleteBlock(l1.ID, l1.Generation, 0, blockSize) {
		t.Fatalf("expected second finisher on already-completed block to be rejected")
	}
}

func TestReservationBasedDataCapsConcurrent(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 20 * 1024 * 1024
	const capBytes = 3 * 1024 * 1024

	s, err := New(Config{
		TotalSize: totalSize,
		BlockSize: blockSize,
		Interfaces: []InterfaceConfig{
			{ID: "usb", Name: "USB Tether", Metered: true, CapBytes: capBytes, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	// Simulate 4 concurrent workers requesting leases simultaneously; total
	// reserved + downloaded must never exceed 3 MiB.
	var wg sync.WaitGroup
	var leases []*Lease
	var mu sync.Mutex
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l, ok := s.AcquireLease("usb"); ok {
				mu.Lock()
				leases = append(leases, l)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(leases) != 3 {
		t.Fatalf("expected exactly 3 leases within 3 MiB cap, got %d", len(leases))
	}

	for _, l := range leases {
		if !s.CompleteBlock(l.ID, l.Generation, l.StartBlock, blockSize) {
			t.Fatalf("CompleteBlock failed")
		}
		s.ReleaseLease(l.ID)
	}

	if _, ok := s.AcquireLease("usb"); ok {
		t.Fatalf("expected cap exhaustion after 3 MiB downloaded")
	}
	st := s.Stats().Interfaces[0]
	if st.DownloadedBytes != capBytes || !st.CapExhausted {
		t.Fatalf("unexpected cap stats: %+v", st)
	}
}

func TestAIMDAndTokenBucket(t *testing.T) {
	now := time.Now()
	aimd := NewAIMDController(8)
	if aimd.TargetWorkers() != 2 {
		t.Fatalf("expected initial workers=2, got %d", aimd.TargetWorkers())
	}

	// Ramp up on growth.
	now = now.Add(4 * time.Second)
	if w := aimd.OnSample(now, 1_000_000, 2); w != 3 {
		t.Fatalf("expected ramp up to 3, got %d", w)
	}
	now = now.Add(4 * time.Second)
	if w := aimd.OnSample(now, 1_500_000, 3); w != 4 {
		t.Fatalf("expected ramp up to 4, got %d", w)
	}

	// 429 Retry-After halves workers and enforces backoff.
	retryDur, ok := ParseRetryAfter("3", now)
	if !ok || retryDur != 3*time.Second {
		t.Fatalf("ParseRetryAfter = (%v, %v), want 3s", retryDur, ok)
	}
	if w := aimd.OnThrottle(now, retryDur); w != 2 {
		t.Fatalf("expected multiplicative decrease to 2, got %d", w)
	}
	if aimd.CanSpawn(now.Add(1*time.Second), 0) {
		t.Fatalf("should not allow spawn during Retry-After backoff")
	}
	if !aimd.CanSpawn(now.Add(4*time.Second), 0) {
		t.Fatalf("should allow spawn after Retry-After backoff expires")
	}

	// TokenBucket + LimitedReader smoke test.
	tb := NewTokenBucket(256 * 1024)
	data := bytes.Repeat([]byte("a"), 128*1024)
	lr := NewLimitedReader(context.Background(), bytes.NewReader(data), tb, nil)
	out, err := io.ReadAll(lr)
	if err != nil || len(out) != len(data) {
		t.Fatalf("LimitedReader failed: len=%d err=%v", len(out), err)
	}
}

func TestAdaptiveAIMDHighSpeedAndMeteredLimits(t *testing.T) {
	now := time.Now()

	// 1. Unlimited link starting at 4 workers scales cleanly up to 16 workers when
	// throughput > 8 MiB/s with zero 429/timeout errors.
	fast := NewInterfaceAIMDController(8, false)
	if fast.TargetWorkers() != 4 {
		t.Fatalf("expected initial unlimited workers=4, got %d", fast.TargetWorkers())
	}
	bps := 10.0 * 1024 * 1024
	for i := 0; i < 16; i++ {
		now = now.Add(3 * time.Second)
		bps *= 1.08
		fast.OnSample(now, bps, fast.TargetWorkers())
	}
	if fast.TargetWorkers() != 16 {
		t.Fatalf("expected fast unlimited link to saturate to 16 workers, got %d", fast.TargetWorkers())
	}
	if halved := fast.OnThrottle(now, 2*time.Second); halved != 8 {
		t.Fatalf("expected OnThrottle to halve 16->8, got %d", halved)
	}

	// 2. Metered link stays conservative: starts at 2 and never exceeds 4 even at >20 MiB/s.
	metered := NewInterfaceAIMDController(16, true)
	if metered.TargetWorkers() != 2 {
		t.Fatalf("expected initial metered workers=2, got %d", metered.TargetWorkers())
	}
	mbps := 20.0 * 1024 * 1024
	for i := 0; i < 10; i++ {
		now = now.Add(3 * time.Second)
		mbps *= 1.08
		metered.OnSample(now, mbps, metered.TargetWorkers())
	}
	if metered.TargetWorkers() != 4 {
		t.Fatalf("expected metered link capped at 4 workers, got %d", metered.TargetWorkers())
	}

	// 3. Explicit low cap (e.g. Gaming Safe = 4) never scales beyond user limit.
	gaming := NewInterfaceAIMDController(4, false)
	if gaming.TargetWorkers() != 4 {
		t.Fatalf("expected explicit cap=4 initial workers=4, got %d", gaming.TargetWorkers())
	}
	now = now.Add(3 * time.Second)
	if w := gaming.OnSample(now, 25*1024*1024, 4); w != 4 {
		t.Fatalf("expected explicit cap=4 to stay at 4 workers, got %d", w)
	}
}
