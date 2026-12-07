package scheduler

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAIMDMaxConns   = 8
	highSpeedAIMDMaxConns = 16
	meteredAIMDMaxConns   = 4
	highSpeedThresholdBps = 8 * 1024 * 1024 // 8 MiB/s
	aimdProbeInterval     = 2 * time.Second
	defaultThrottleWait   = 2 * time.Second
	maxRetryAfterWait     = 30 * time.Second
	minAdditiveGrowthRate = 1.05
)

// AIMDController regulates worker concurrency per interface/host using
// additive increase on sustained throughput growth and multiplicative decrease
// on HTTP 429/503 or timeout spikes.
type AIMDController struct {
	mu                sync.Mutex
	maxConns          int
	highSpeedBoostCap int
	metered           bool
	hadError          bool
	targetWorkers     int
	lastAdjust        time.Time
	lastThroughput    float64
	backoffUntil      time.Time
}

// NewAIMDController creates an AIMD controller starting at min(2, maxConns).
func NewAIMDController(maxConns int) *AIMDController {
	if maxConns <= 0 {
		maxConns = defaultAIMDMaxConns
	}
	start := 2
	if maxConns < start {
		start = maxConns
	}
	return &AIMDController{
		maxConns:      maxConns,
		targetWorkers: start,
		lastAdjust:    time.Now(),
	}
}

// NewInterfaceAIMDController configures AIMD concurrency per interface link type:
//   - Unlimited links start moderately (4 workers) and can automatically saturate
//     fast 200+ Mbps links up to 16 workers when observed throughput exceeds 8 MiB/s
//     without HTTP 429/timeout errors.
//   - Metered/slow links stay conservative (2 initial, capped at 4 workers).
func NewInterfaceAIMDController(maxConns int, metered bool) *AIMDController {
	if maxConns <= 0 {
		maxConns = highSpeedAIMDMaxConns
	}

	if metered {
		if maxConns > meteredAIMDMaxConns {
			maxConns = meteredAIMDMaxConns
		}
		start := 2
		if maxConns < start {
			start = maxConns
		}
		return &AIMDController{
			maxConns:      maxConns,
			metered:       true,
			targetWorkers: start,
			lastAdjust:    time.Now(),
		}
	}

	boostCap := 0
	if maxConns >= defaultAIMDMaxConns && maxConns < highSpeedAIMDMaxConns {
		boostCap = highSpeedAIMDMaxConns
	}
	start := 4
	if maxConns < start {
		start = maxConns
	}
	return &AIMDController{
		maxConns:          maxConns,
		highSpeedBoostCap: boostCap,
		targetWorkers:     start,
		lastAdjust:        time.Now(),
	}
}

// TargetWorkers returns the current allowed concurrent worker count.
func (a *AIMDController) TargetWorkers() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.targetWorkers
}

// BackoffRemaining reports how long workers should pause before dialing again.
func (a *AIMDController) BackoffRemaining(now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Before(a.backoffUntil) {
		return a.backoffUntil.Sub(now)
	}
	return 0
}

// CanSpawn reports whether an additional worker may start given active count.
func (a *AIMDController) CanSpawn(now time.Time, active int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Before(a.backoffUntil) {
		return false
	}
	return active < a.targetWorkers
}

// OnSample updates AIMD additive increase based on observed aggregate bps.
func (a *AIMDController) OnSample(now time.Time, throughputBps float64, activeWorkers int) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	if now.Before(a.backoffUntil) {
		return a.targetWorkers
	}
	if now.Sub(a.lastAdjust) < aimdProbeInterval {
		return a.targetWorkers
	}

	if !a.metered && !a.hadError && throughputBps > highSpeedThresholdBps && a.highSpeedBoostCap > a.maxConns {
		a.maxConns = a.highSpeedBoostCap
	}

	if activeWorkers >= a.targetWorkers && a.targetWorkers < a.maxConns {
		if a.lastThroughput == 0 || throughputBps >= a.lastThroughput*minAdditiveGrowthRate {
			a.targetWorkers++
		}
	}
	a.lastThroughput = throughputBps
	a.lastAdjust = now
	return a.targetWorkers
}

// OnThrottle applies multiplicative decrease on HTTP 429/503 and honors Retry-After.
func (a *AIMDController) OnThrottle(now time.Time, retryAfter time.Duration) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.hadError = true
	a.targetWorkers /= 2
	if a.targetWorkers < 1 {
		a.targetWorkers = 1
	}

	wait := retryAfter
	if wait <= 0 {
		wait = defaultThrottleWait
	}
	if wait > maxRetryAfterWait {
		wait = maxRetryAfterWait
	}
	until := now.Add(wait)
	if until.After(a.backoffUntil) {
		a.backoffUntil = until
	}
	a.lastAdjust = now
	a.lastThroughput = 0
	return a.targetWorkers
}

// OnTimeout reduces concurrency conservatively on transient socket timeouts.
func (a *AIMDController) OnTimeout(now time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.hadError = true
	next := (a.targetWorkers * 3) / 4
	if next >= a.targetWorkers && a.targetWorkers > 1 {
		next = a.targetWorkers - 1
	}
	if next < 1 {
		next = 1
	}
	a.targetWorkers = next
	a.lastAdjust = now
	a.lastThroughput = 0
	return a.targetWorkers
}

// ParseRetryAfter parses an HTTP Retry-After header (seconds or HTTP-date).
func ParseRetryAfter(headerVal string, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(headerVal)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0, true
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}
