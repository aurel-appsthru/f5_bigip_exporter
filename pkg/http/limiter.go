package http

import (
	"context"
	"sync"
)

// limiter bounds the number of requests in flight. A nil limiter means no
// limit.
type limiter chan struct{}

// acquire blocks until a slot is free or ctx is done. Every successful call
// must be followed by a call to release.
func (l limiter) acquire(ctx context.Context) error {
	if l == nil {
		return nil
	}
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l limiter) release() {
	if l != nil {
		<-l
	}
}

// limiterCache holds one limiter per target. A client only lives for one
// probe, so the limiter has to outlive it: otherwise two simultaneous scrapes
// of the same BIG-IP would each get their own allowance.
type limiterCache struct {
	mu       sync.Mutex
	limiters map[string]limiter
}

var globalLimiterCache = &limiterCache{limiters: make(map[string]limiter)}

// get returns the limiter shared by all clients of target, or nil when limit
// is 0.
func (lc *limiterCache) get(target string, limit int) limiter {
	if limit <= 0 {
		return nil
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	l, ok := lc.limiters[target]
	if !ok || cap(l) != limit {
		l = make(limiter, limit)
		lc.limiters[target] = l
	}
	return l
}
