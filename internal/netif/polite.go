package netif

import (
	"context"
	"sync"
	"time"
)

const (
	DefaultPoliteProbeInterval    = 1500 * time.Millisecond
	DefaultPoliteSpikeThresholdMs = 40.0
	DefaultPoliteMinRateBps       = 256 * 1024       // 256 KiB/s floor
	DefaultPoliteMaxRateBps       = 20 * 1024 * 1024 // 20 MiB/s recovery ceiling before releasing cap
	DefaultPoliteBackoffFactor    = 0.6
)

// RateSetter is implemented by rate limiters such as *scheduler.TokenBucket.
type RateSetter interface {
	SetRate(bytesPerSec int64)
	Rate() int64
}

// RTTProber measures lightweight application-layer latency (ms) to the active
// gateway or reference edge without requiring Admin privileges or QoS drivers.
type RTTProber interface {
	ProbeRTT(ctx context.Context) (rttMs float64, target string, err error)
}

// PoliteConfig configures application-layer gateway RTT probing and AIMD
// backoff to prevent active downloads from lagging calls or games.
type PoliteConfig struct {
	Enabled          bool          `json:"enabled"`
	ProbeInterval    time.Duration `json:"probe_interval_ns,omitempty"`
	SpikeThresholdMs float64       `json:"spike_threshold_ms"`
	MinRateBps       int64         `json:"min_rate_bps"`
	MaxRateBps       int64         `json:"max_rate_bps"`
	BackoffFactor    float64       `json:"backoff_factor"`
}

// Normalize applies defaults to unset PoliteConfig fields.
func (c PoliteConfig) Normalize() PoliteConfig {
	out := c
	if out.ProbeInterval <= 0 {
		out.ProbeInterval = DefaultPoliteProbeInterval
	}
	if out.SpikeThresholdMs <= 0 {
		out.SpikeThresholdMs = DefaultPoliteSpikeThresholdMs
	}
	if out.MinRateBps <= 0 {
		out.MinRateBps = DefaultPoliteMinRateBps
	}
	if out.MaxRateBps <= 0 {
		out.MaxRateBps = DefaultPoliteMaxRateBps
	}
	if out.MaxRateBps < out.MinRateBps {
		out.MaxRateBps = out.MinRateBps
	}
	if out.BackoffFactor <= 0 || out.BackoffFactor >= 1.0 {
		out.BackoffFactor = DefaultPoliteBackoffFactor
	}
	return out
}

// PoliteTelemetry captures live Polite Mode state for the Desktop UI & API.
type PoliteTelemetry struct {
	Enabled       bool      `json:"enabled"`
	State         string    `json:"state"` // "disabled", "monitoring", "throttling"
	BaselineRTTMs float64   `json:"baseline_rtt_ms"`
	CurrentRTTMs  float64   `json:"current_rtt_ms"`
	TargetRateBps int64     `json:"target_rate_bps"` // 0 = unlimited
	GatewayTarget string    `json:"gateway_target,omitempty"`
	BackoffEvents int64     `json:"backoff_events"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PoliteController continuously probes gateway RTT and adjusts RateSetter via
// AIMD backoff during latency spikes.
type PoliteController struct {
	mu            sync.Mutex
	cfg           PoliteConfig
	prober        RTTProber
	limiter       RateSetter
	baselineRTTMs float64
	currentRTTMs  float64
	gatewayTarget string
	stableStreak  int
	backoffEvents int64
	state         string
	updatedAt     time.Time

	cancel context.CancelFunc
	doneCh chan struct{}
}

// NewPoliteController creates a PoliteController bound to prober and limiter.
func NewPoliteController(cfg PoliteConfig, prober RTTProber, limiter RateSetter) *PoliteController {
	norm := cfg.Normalize()
	st := "disabled"
	if norm.Enabled {
		st = "monitoring"
	}
	return &PoliteController{
		cfg:     norm,
		prober:  prober,
		limiter: limiter,
		state:   st,
	}
}

// Start begins periodic background RTT probing until ctx cancels or Close runs.
func (p *PoliteController) Start(ctx context.Context) {
	p.mu.Lock()
	if p.cancel != nil {
		p.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	p.cancel = cancel
	p.doneCh = done
	interval := p.cfg.ProbeInterval
	p.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		p.Step(runCtx)
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				p.Step(runCtx)
			}
		}
	}()
}

// Close stops background probing and clears any Polite Mode rate cap.
func (p *PoliteController) Close() {
	p.mu.Lock()
	cancel := p.cancel
	done := p.doneCh
	p.cancel = nil
	p.doneCh = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	if p.limiter != nil {
		p.limiter.SetRate(0)
	}
}

// UpdateConfig dynamically updates Polite Mode configuration.
func (p *PoliteController) UpdateConfig(cfg PoliteConfig) {
	norm := cfg.Normalize()
	p.mu.Lock()
	p.cfg = norm
	if !norm.Enabled {
		p.state = "disabled"
		p.stableStreak = 0
		if p.limiter != nil {
			p.limiter.SetRate(0)
		}
	} else if p.state == "disabled" {
		p.state = "monitoring"
	}
	p.mu.Unlock()
}

// Telemetry returns a thread-safe snapshot of Polite Mode metrics.
func (p *PoliteController) Telemetry() PoliteTelemetry {
	p.mu.Lock()
	defer p.mu.Unlock()
	var rate int64
	if p.limiter != nil {
		rate = p.limiter.Rate()
	}
	return PoliteTelemetry{
		Enabled:       p.cfg.Enabled,
		State:         p.state,
		BaselineRTTMs: p.baselineRTTMs,
		CurrentRTTMs:  p.currentRTTMs,
		TargetRateBps: rate,
		GatewayTarget: p.gatewayTarget,
		BackoffEvents: p.backoffEvents,
		UpdatedAt:     p.updatedAt,
	}
}

// Step performs a single RTT probe + AIMD rate update and returns telemetry.
func (p *PoliteController) Step(ctx context.Context) PoliteTelemetry {
	p.mu.Lock()
	cfg := p.cfg
	prober := p.prober
	limiter := p.limiter
	p.mu.Unlock()

	if !cfg.Enabled {
		if limiter != nil && limiter.Rate() != 0 {
			limiter.SetRate(0)
		}
		p.mu.Lock()
		p.state = "disabled"
		p.updatedAt = time.Now()
		p.mu.Unlock()
		return p.Telemetry()
	}

	if prober == nil {
		return p.Telemetry()
	}

	pCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	rttMs, target, err := prober.ProbeRTT(pCtx)
	cancel()
	if err != nil || rttMs <= 0 {
		return p.Telemetry()
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.currentRTTMs = rttMs
	if target != "" {
		p.gatewayTarget = target
	}
	p.updatedAt = time.Now()

	if p.baselineRTTMs == 0 {
		p.baselineRTTMs = rttMs
		p.state = "monitoring"
		return p.telemetryLocked()
	}

	// Track quiet-network baseline downward rapidly and upward slowly when stable.
	if rttMs < p.baselineRTTMs {
		p.baselineRTTMs = 0.5*rttMs + 0.5*p.baselineRTTMs
	}

	spikeLimit := p.baselineRTTMs + cfg.SpikeThresholdMs
	if rttMs > spikeLimit {
		p.stableStreak = 0
		p.state = "throttling"
		p.backoffEvents++
		if limiter != nil {
			curRate := limiter.Rate()
			var nextRate int64
			if curRate <= 0 {
				nextRate = int64(float64(cfg.MaxRateBps) * 0.4)
			} else {
				nextRate = int64(float64(curRate) * cfg.BackoffFactor)
			}
			if nextRate < cfg.MinRateBps {
				nextRate = cfg.MinRateBps
			}
			limiter.SetRate(nextRate)
		}
		return p.telemetryLocked()
	}

	// Update baseline gradually during normal conditions.
	p.baselineRTTMs = 0.1*rttMs + 0.9*p.baselineRTTMs
	p.stableStreak++

	if limiter != nil && limiter.Rate() > 0 {
		if p.stableStreak >= 2 {
			curRate := limiter.Rate()
			step := curRate / 3
			if step < 256*1024 {
				step = 256 * 1024
			}
			nextRate := curRate + step
			if nextRate >= cfg.MaxRateBps {
				limiter.SetRate(0)
				p.state = "monitoring"
			} else {
				limiter.SetRate(nextRate)
				p.state = "throttling"
			}
		}
	} else {
		p.state = "monitoring"
	}

	return p.telemetryLocked()
}

func (p *PoliteController) telemetryLocked() PoliteTelemetry {
	var rate int64
	if p.limiter != nil {
		rate = p.limiter.Rate()
	}
	return PoliteTelemetry{
		Enabled:       p.cfg.Enabled,
		State:         p.state,
		BaselineRTTMs: p.baselineRTTMs,
		CurrentRTTMs:  p.currentRTTMs,
		TargetRateBps: rate,
		GatewayTarget: p.gatewayTarget,
		BackoffEvents: p.backoffEvents,
		UpdatedAt:     p.updatedAt,
	}
}
