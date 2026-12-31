package appchannel

import (
	"net"
	"strings"
	"sync"
	"time"
)

type fixedWindowLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	clock  func() time.Time
	counts map[string]windowBucket
}

type windowBucket struct {
	start time.Time
	count int
}

func newFixedWindowLimiter(limit int, clock func() time.Time) *fixedWindowLimiter {
	if limit <= 0 {
		limit = 60
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &fixedWindowLimiter{
		limit:  limit,
		window: time.Minute,
		clock:  clock,
		counts: map[string]windowBucket{},
	}
}

// retryAfter is how long the caller of a refused key has to wait.
func (l *fixedWindowLimiter) retryAfter(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(0, l.counts[key].start.Add(l.window).Sub(l.clock().UTC()))
}

func newEstateOpenLimiter(clock func() time.Time) *fixedWindowLimiter {
	l := newFixedWindowLimiter(estateOpenAttempts, clock)
	l.window = estateOpenWindow
	return l
}

func (l *fixedWindowLimiter) Allow(key string) bool {
	if l == nil {
		return false
	}
	now := l.clock().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.counts) >= 4096 {
		for k, b := range l.counts {
			if now.Sub(b.start) >= l.window {
				delete(l.counts, k)
			}
		}
		if _, exists := l.counts[key]; !exists && len(l.counts) >= 4096 {
			var oldestKey string
			var oldestTime time.Time
			for k, b := range l.counts {
				if oldestKey == "" || b.start.Before(oldestTime) {
					oldestKey = k
					oldestTime = b.start
				}
			}
			if oldestKey != "" {
				delete(l.counts, oldestKey)
			}
		}
	}
	b, ok := l.counts[key]
	if !ok || now.Sub(b.start) >= l.window {
		l.counts[key] = windowBucket{start: now, count: 1}
		return true
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	l.counts[key] = b
	return true
}

func remoteAddrIP(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return "unknown"
	}
	if strings.HasPrefix(trimmed, "relay-session:") {
		return trimmed
	}
	host, _, err := net.SplitHostPort(trimmed)
	if err == nil && host != "" {
		return host
	}
	return trimmed
}
