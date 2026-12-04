// Package ratelimit is an in-process token-bucket limiter keyed by string
// (API key id, client IP). Limits are per replica.
package ratelimit

import (
	"math"
	"sync"
	"time"
)

// Limiter holds one bucket per key.
type Limiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	buckets map[string]*bucket
	now     func() time.Time
	lastGC  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New returns a limiter allowing rps sustained and burst at once.
func New(rps float64, burst int) *Limiter {
	return &Limiter{rate: rps, burst: float64(burst), buckets: map[string]*bucket{}, now: time.Now}
}

// Decision is the outcome of Allow.
type Decision struct {
	OK         bool
	Limit      int
	Remaining  int
	RetryAfter time.Duration
}

// Allow takes one token for key.
func (l *Limiter) Allow(key string) Decision {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastGC) > time.Minute {
		l.gc(now)
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	d := Decision{Limit: int(l.burst)}
	if b.tokens >= 1 {
		b.tokens--
		d.OK = true
		d.Remaining = int(b.tokens)
		return d
	}
	d.RetryAfter = time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	if d.RetryAfter < time.Second {
		d.RetryAfter = time.Second
	}
	return d
}

// gc drops buckets that have refilled completely.
func (l *Limiter) gc(now time.Time) {
	l.lastGC = now
	full := time.Duration(l.burst / l.rate * float64(time.Second))
	for k, b := range l.buckets {
		if now.Sub(b.last) > full {
			delete(l.buckets, k)
		}
	}
}
