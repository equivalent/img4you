package main

import (
	"sync"
	"syscall"
	"time"
)

// UploadLimiter caps how many uploads one client IP may attempt within a
// sliding window. Every attempt counts, including rejected ones, so a script
// sending broken files is slowed down too. A nil *UploadLimiter allows all.
type UploadLimiter struct {
	max    int
	window time.Duration
	now    func() time.Time // stubbed in tests

	mu        sync.Mutex
	hits      map[string][]time.Time
	lastPrune time.Time
}

// NewUploadLimiter returns nil (no limit) when max is 0 or less.
func NewUploadLimiter(max int, window time.Duration) *UploadLimiter {
	if max <= 0 {
		return nil
	}
	return &UploadLimiter{max: max, window: window, now: time.Now, hits: make(map[string][]time.Time)}
}

// Allow records an attempt for ip and reports whether it is within the limit.
// When it is not, retryAfter says how long until the oldest attempt leaves
// the window.
func (l *UploadLimiter) Allow(ip string) (ok bool, retryAfter time.Duration) {
	if l == nil {
		return true, 0
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	// Forget idle clients now and then so the map does not grow forever.
	if now.Sub(l.lastPrune) > l.window {
		for k, times := range l.hits {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(l.hits, k)
			}
		}
		l.lastPrune = now
	}

	times := l.hits[ip]
	i := 0
	for i < len(times) && !times[i].After(cutoff) {
		i++
	}
	times = times[i:]
	if len(times) >= l.max {
		l.hits[ip] = times
		return false, times[0].Sub(cutoff)
	}
	l.hits[ip] = append(times, now)
	return true, 0
}

// diskFreeBytes reports the space available to the app on the filesystem
// holding path. A package variable so tests can stub it.
var diskFreeBytes = func(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
