package scheduler

import (
	"testing"
	"time"
)

func TestBoostBudgetPrimaryOnly(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 8 * blockSize

	s, err := New(Config{
		TotalSize: totalSize,
		BlockSize: blockSize,
		Budget: BoostBudgetPolicy{
			Mode: BudgetPrimaryOnly,
		},
		Interfaces: []InterfaceConfig{
			{ID: "eth", Name: "Ethernet", Metered: false, Enabled: true},
			{ID: "usb", Name: "iPhone USB", Metered: true, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	if _, ok := s.AcquireLease("usb"); ok {
		t.Fatalf("metered interface must not acquire leases under BudgetPrimaryOnly")
	}
	if s.CanParticipate("usb") {
		t.Fatalf("CanParticipate(usb) must be false under BudgetPrimaryOnly")
	}
	if _, ok := s.AcquireLease("eth"); !ok {
		t.Fatalf("unlimited primary interface should acquire lease")
	}
}

func TestBoostBudgetTailRescueAndXRayMap(t *testing.T) {
	const blockSize = 1024 * 1024
	const totalSize = 20 * blockSize // 20 MiB; 95% threshold = 19 MiB
	const meteredCap = 2 * blockSize

	now := time.Unix(1700000000, 0)
	s, err := New(Config{
		TotalSize:     totalSize,
		BlockSize:     blockSize,
		StallDuration: 4 * time.Second,
		Budget: BoostBudgetPolicy{
			Mode:             BudgetTailRescue,
			TailThresholdPct: 0.95,
			MeteredCapBytes:  meteredCap,
			AllowStallRescue: true,
		},
		Interfaces: []InterfaceConfig{
			{ID: "eth", Name: "Ethernet", Metered: false, Enabled: true},
			{ID: "usb", Name: "iPhone USB", Metered: true, Enabled: true},
		},
		NowFunc: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}

	// Below 95% and with healthy primary, metered interface must stay at 0 bytes.
	if _, ok := s.AcquireLease("usb"); ok {
		t.Fatalf("metered interface must stay idle below 95%% tail threshold")
	}

	// Complete first 18 blocks (90%) via eth -> still below 95%.
	for b := int64(0); b < 18; b++ {
		l, ok := s.AcquireLease("eth")
		if !ok {
			t.Fatalf("AcquireLease(eth) failed at block %d", b)
		}
		if !s.CompleteBlock(l.ID, l.Generation, l.StartBlock, blockSize) {
			t.Fatalf("CompleteBlock(%d) failed", b)
		}
		s.ReleaseLease(l.ID)
	}
	if _, ok := s.AcquireLease("usb"); ok {
		t.Fatalf("metered interface must stay idle at 90%%")
	}

	// Complete block 18 (95%) -> TailRescue unlocks metered interface!
	l18, ok := s.AcquireLease("eth")
	if !ok {
		t.Fatalf("AcquireLease(eth) at block 18 failed")
	}
	s.CompleteBlock(l18.ID, l18.Generation, l18.StartBlock, blockSize)
	s.ReleaseLease(l18.ID)

	lTail, ok := s.AcquireLease("usb")
	if !ok {
		t.Fatalf("expected metered interface to unlock at 95%% tail")
	}
	s.CompleteBlock(lTail.ID, lTail.Generation, lTail.StartBlock, blockSize)
	s.ReleaseLease(lTail.ID)

	// Verify X-Ray BlockMap reflects eth ownership on 0..18 and usb on 19.
	cells := s.BlockMap(20)
	if len(cells) != 20 {
		t.Fatalf("expected 20 XRay cells, got %d", len(cells))
	}
	if cells[0].State != "done" || cells[0].IfaceID != "eth" {
		t.Fatalf("cell 0 = %+v, want done/eth", cells[0])
	}
	if cells[19].State != "done" || cells[19].IfaceID != "usb" {
		t.Fatalf("cell 19 = %+v, want done/usb", cells[19])
	}

	// Coalesced BlockMap (10 bins) produces exactly 10 bins.
	binned := s.BlockMap(10)
	if len(binned) != 10 {
		t.Fatalf("expected 10 coalesced bins, got %d", len(binned))
	}
}
