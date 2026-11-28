package server

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	rateLimitWindow      = 4 * time.Minute
	rateLimitMaxFailures = 4
	rateLimitDedup       = 1500 * time.Millisecond
)

// RateLimiter blocks IPs with >=4 failed auth attempts within 4 minutes.
// Only failed attempts are recorded so valid polling never triggers lockouts.
type RateLimiter struct {
	mu            sync.Mutex
	trustProxy    bool
	failures      map[string][]time.Time
	lastFailureAt map[string]time.Time
	now           func() time.Time
}

func NewRateLimiter(trustProxy bool) *RateLimiter {
	return &RateLimiter{
		trustProxy:    trustProxy,
		failures:      make(map[string][]time.Time),
		lastFailureAt: make(map[string]time.Time),
		now:           time.Now,
	}
}

func (rl *RateLimiter) ClientIP(r *http.Request) string {
	if rl.trustProxy {
		if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
			return realIP
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				if p := strings.TrimSpace(parts[i]); p != "" {
					return p
				}
			}
		}
	}
	return "local"
}

func (rl *RateLimiter) recentLocked(ip string, now time.Time) []time.Time {
	existing := rl.failures[ip]
	if len(existing) == 0 {
		return nil
	}
	kept := existing[:0]
	for _, t := range existing {
		if now.Sub(t) < rateLimitWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(rl.failures, ip)
		delete(rl.lastFailureAt, ip)
		return nil
	}
	rl.failures[ip] = kept
	return kept
}

func (rl *RateLimiter) IsLockedOut(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return len(rl.recentLocked(ip, rl.now())) >= rateLimitMaxFailures
}

func (rl *RateLimiter) RecordFailure(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	if last, ok := rl.lastFailureAt[ip]; ok && now.Sub(last) < rateLimitDedup {
		return
	}
	rl.lastFailureAt[ip] = now
	arr := rl.recentLocked(ip, now)
	rl.failures[ip] = append(arr, now)

	if len(rl.failures) > 2048 || len(rl.lastFailureAt) > 2048 {
		for k, times := range rl.failures {
			allOld := true
			for _, t := range times {
				if now.Sub(t) < rateLimitWindow {
					allOld = false
					break
				}
			}
			if allOld {
				delete(rl.failures, k)
				delete(rl.lastFailureAt, k)
			}
		}
		for k, t := range rl.lastFailureAt {
			if now.Sub(t) >= rateLimitWindow {
				delete(rl.lastFailureAt, k)
			}
		}
	}
}
