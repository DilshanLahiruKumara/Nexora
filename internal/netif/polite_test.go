package netif

import (
	"context"
	"sync"
	"testing"
)

type fakeRateLimiter struct {
	mu   sync.Mutex
	rate int64
}

func (f *fakeRateLimiter) SetRate(bps int64) {
	f.mu.Lock()
	f.rate = bps
	f.mu.Unlock()
}

func (f *fakeRateLimiter) Rate() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rate
}

type fakeRTTProber struct {
	samples []float64
	idx     int
}

func (p *fakeRTTProber) ProbeRTT(_ context.Context) (float64, string, error) {
	if len(p.samples) == 0 {
		return 5.0, "192.168.1.1:80", nil
	}
	v := p.samples[p.idx]
	if p.idx+1 < len(p.samples) {
		p.idx++
	}
	return v, "192.168.1.1:80", nil
}

func TestPoliteModeAIMDBackoffAndRecovery(t *testing.T) {
	limiter := &fakeRateLimiter{}
	prober := &fakeRTTProber{
		samples: []float64{
			4.0,   // baseline init
			5.0,   // normal
			65.0,  // spike (> 4.5 + 40) -> throttle!
			75.0,  // sustained spike -> multiplicative backoff
			90.0,  // sustained spike -> further backoff
			5.0,   // calm 1
			4.5,   // calm 2 -> ramp up
			4.0,   // calm 3 -> ramp up
			4.0,   // calm 4 -> ramp up
			4.0,   // calm 5 -> ramp up back to unlimited
		},
	}

	ctrl := NewPoliteController(PoliteConfig{
		Enabled:          true,
		SpikeThresholdMs: 40.0,
		MinRateBps:       512 * 1024,
		MaxRateBps:       4 * 1024 * 1024,
		BackoffFactor:    0.5,
	}, prober, limiter)

	ctx := context.Background()

	// Step 1 & 2: baseline calibration, no throttle.
	tel := ctrl.Step(ctx)
	if tel.State != "monitoring" || tel.TargetRateBps != 0 {
		t.Fatalf("expected monitoring/unlimited after init, got %+v", tel)
	}
	tel = ctrl.Step(ctx)
	if tel.State != "monitoring" || tel.TargetRateBps != 0 {
		t.Fatalf("expected monitoring/unlimited on normal RTT, got %+v", tel)
	}

	// Step 3: spike triggers throttling.
	tel = ctrl.Step(ctx)
	if tel.State != "throttling" || tel.TargetRateBps <= 0 {
		t.Fatalf("expected throttling on RTT spike, got %+v", tel)
	}
	firstThrottled := tel.TargetRateBps

	// Step 4 & 5: sustained spikes halve rate down toward MinRateBps floor.
	tel = ctrl.Step(ctx)
	if tel.TargetRateBps >= firstThrottled {
		t.Fatalf("expected multiplicative backoff below %d, got %d", firstThrottled, tel.TargetRateBps)
	}
	tel = ctrl.Step(ctx)
	if tel.TargetRateBps < 512*1024 {
		t.Fatalf("rate fell below MinRateBps floor: %d", tel.TargetRateBps)
	}

	// Calm steps recover rate back to unlimited (0).
	for i := 0; i < 8; i++ {
		tel = ctrl.Step(ctx)
	}
	if tel.State != "monitoring" || tel.TargetRateBps != 0 {
		t.Fatalf("expected recovery to monitoring/unlimited after calm RTT, got %+v", tel)
	}
}
