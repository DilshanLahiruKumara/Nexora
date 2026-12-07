// Package scheduler implements Nexora's dynamic time-sized lease scheduler,
// 256 MiB sliding-window tracking, upper-half tail stealing, AIMD concurrency
// control, reservation-based data caps, and read-side token-bucket rate limits.
package scheduler

import (
	"context"
	"io"
	"sync"
	"time"
)

// TokenBucket enforces a thread-safe bytes/sec rate limit. A rate <= 0 means
// unlimited.
type TokenBucket struct {
	mu          sync.Mutex
	bytesPerSec int64
	burst       float64
	tokens      float64
	last        time.Time
}

// NewTokenBucket creates a rate limiter allowing bytesPerSec bytes/sec.
func NewTokenBucket(bytesPerSec int64) *TokenBucket {
	tb := &TokenBucket{last: time.Now()}
	tb.SetRate(bytesPerSec)
	return tb
}

// SetRate dynamically updates the rate limit in bytes/sec (<= 0 = unlimited).
func (b *TokenBucket) SetRate(bytesPerSec int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bytesPerSec = bytesPerSec
	if bytesPerSec <= 0 {
		b.burst = 0
		b.tokens = 0
		return
	}
	burst := float64(bytesPerSec) / 4.0
	if burst < 64*1024 {
		burst = 64 * 1024
	}
	b.burst = burst
	if b.tokens > b.burst || b.tokens == 0 {
		b.tokens = b.burst
	}
	b.last = time.Now()
}

// Rate returns the configured bytes/sec limit (0 = unlimited).
func (b *TokenBucket) Rate() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bytesPerSec
}

// Wait consumes n tokens, sleeping until enough tokens accrue or ctx cancels.
func (b *TokenBucket) Wait(ctx context.Context, n int) error {
	if b == nil || n <= 0 {
		return nil
	}

	remaining := n
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}

		b.mu.Lock()
		if b.bytesPerSec <= 0 {
			b.mu.Unlock()
			return nil
		}

		now := time.Now()
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * float64(b.bytesPerSec)
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
			b.last = now
		}

		chunk := remaining
		if float64(chunk) > b.burst {
			chunk = int(b.burst)
		}

		if b.tokens >= float64(chunk) {
			b.tokens -= float64(chunk)
			remaining -= chunk
			b.mu.Unlock()
			continue
		}

		deficit := float64(chunk) - b.tokens
		waitDur := time.Duration((deficit / float64(b.bytesPerSec)) * float64(time.Second))
		if waitDur < time.Millisecond {
			waitDur = time.Millisecond
		}
		b.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// LimitedReader enforces optional per-interface and global TokenBuckets on
// every Read call.
type LimitedReader struct {
	r      io.Reader
	ctx    context.Context
	iface  *TokenBucket
	global *TokenBucket
	extra  []*TokenBucket
}

// NewLimitedReader wraps r with context-aware per-interface, global, and
// optional extra (e.g. per-job) TokenBucket limits.
func NewLimitedReader(ctx context.Context, r io.Reader, ifaceLimit, globalLimit *TokenBucket, extra ...*TokenBucket) *LimitedReader {
	return &LimitedReader{
		r:      r,
		ctx:    ctx,
		iface:  ifaceLimit,
		global: globalLimit,
		extra:  extra,
	}
}

func (lr *LimitedReader) Read(p []byte) (int, error) {
	if err := lr.ctx.Err(); err != nil {
		return 0, err
	}
	// Cap single reads to keep token pacing smooth at low speeds.
	maxChunk := len(p)
	limited := (lr.iface != nil && lr.iface.Rate() > 0) || (lr.global != nil && lr.global.Rate() > 0)
	if !limited {
		for _, eb := range lr.extra {
			if eb != nil && eb.Rate() > 0 {
				limited = true
				break
			}
		}
	}
	if limited {
		if maxChunk > 64*1024 {
			maxChunk = 64 * 1024
		}
	}
	n, err := lr.r.Read(p[:maxChunk])
	if n > 0 {
		if lr.iface != nil {
			if wErr := lr.iface.Wait(lr.ctx, n); wErr != nil {
				return n, wErr
			}
		}
		if lr.global != nil {
			if wErr := lr.global.Wait(lr.ctx, n); wErr != nil {
				return n, wErr
			}
		}
		for _, eb := range lr.extra {
			if eb != nil {
				if wErr := eb.Wait(lr.ctx, n); wErr != nil {
					return n, wErr
				}
			}
		}
	}
	return n, err
}
