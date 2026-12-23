package ratelimit

import (
	"sync"
	"time"
)

type bucket struct {
	tokens  float64
	updated time.Time
	seen    time.Time
}

type Limiter struct {
	mu          sync.Mutex
	rate        float64
	burst       float64
	buckets     map[string]*bucket
	lastCleanup time.Time
}

func New(perMinute, burst int) *Limiter {
	if perMinute <= 0 || burst <= 0 {
		return &Limiter{}
	}
	return &Limiter{rate: float64(perMinute) / 60.0, burst: float64(burst), buckets: map[string]*bucket{}}
}

func (l *Limiter) Enabled() bool { return l != nil && l.rate > 0 && l.burst > 0 }

func (l *Limiter) Allow(key string) bool {
	if !l.Enabled() {
		return true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	item := l.buckets[key]
	if item == nil {
		item = &bucket{tokens: l.burst, updated: now}
		l.buckets[key] = item
	}
	elapsed := now.Sub(item.updated).Seconds()
	if elapsed > 0 {
		item.tokens += elapsed * l.rate
		if item.tokens > l.burst {
			item.tokens = l.burst
		}
	}
	item.updated = now
	item.seen = now
	allowed := item.tokens >= 1
	if allowed {
		item.tokens--
	}
	if l.lastCleanup.IsZero() || now.Sub(l.lastCleanup) > 5*time.Minute {
		cutoff := now.Add(-15 * time.Minute)
		for k, b := range l.buckets {
			if b.seen.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
		l.lastCleanup = now
	}
	return allowed
}

func (l *Limiter) RetryAfter() time.Duration {
	if !l.Enabled() {
		return 0
	}
	seconds := 1.0 / l.rate
	if seconds < 1 {
		seconds = 1
	}
	return time.Duration(seconds * float64(time.Second))
}
