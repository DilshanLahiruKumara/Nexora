package engine

import (
	"sync"
	"time"
)

const defaultSpeedWindow = 2500 * time.Millisecond

type speedSample struct {
	at    time.Time
	bytes int64
}

// rollingSpeedMeter computes instantaneous bytes/sec over a sliding time window
// strictly from newly transferred session bytes (never resumed bytes).
type rollingSpeedMeter struct {
	mu      sync.Mutex
	window  time.Duration
	samples []speedSample
	lastBps float64
}

func newRollingSpeedMeter(startTime time.Time) *rollingSpeedMeter {
	if startTime.IsZero() {
		startTime = time.Now()
	}
	return &rollingSpeedMeter{
		window:  defaultSpeedWindow,
		samples: []speedSample{{at: startTime, bytes: 0}},
	}
}

// Sample records totalSessionBytes at timestamp now and returns the rolling
// instantaneous rate in bytes/sec across the sliding window.
func (m *rollingSpeedMeter) Sample(now time.Time, totalSessionBytes int64) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if totalSessionBytes < 0 {
		totalSessionBytes = 0
	}
	if len(m.samples) == 0 {
		m.samples = append(m.samples, speedSample{at: now, bytes: totalSessionBytes})
		return m.lastBps
	}

	lastIdx := len(m.samples) - 1
	if now.After(m.samples[lastIdx].at) {
		m.samples = append(m.samples, speedSample{at: now, bytes: totalSessionBytes})
	} else {
		m.samples[lastIdx].bytes = totalSessionBytes
	}

	cutoff := now.Add(-m.window)
	// Keep at least one anchor sample at or right before cutoff so dt spans the
	// sliding window smoothly once enough time has elapsed.
	dropUntil := 0
	for dropUntil+1 < len(m.samples)-1 && m.samples[dropUntil+1].at.Before(cutoff) {
		dropUntil++
	}
	if dropUntil > 0 {
		m.samples = append([]speedSample(nil), m.samples[dropUntil:]...)
	}

	oldest := m.samples[0]
	newest := m.samples[len(m.samples)-1]
	deltaBytes := newest.bytes - oldest.bytes
	dt := newest.at.Sub(oldest.at).Seconds()
	if deltaBytes <= 0 || dt <= 0 {
		m.lastBps = 0
		return 0
	}
	if dt < 0.1 {
		dt = 0.1
	}

	m.lastBps = float64(deltaBytes) / dt
	return m.lastBps
}

// Last returns the most recently computed speed in bytes/sec without mutating state.
func (m *rollingSpeedMeter) Last() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastBps
}
