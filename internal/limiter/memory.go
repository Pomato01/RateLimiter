package limiter

import (
	"context"
	"sync"
	"time"
)

type window struct {
	start time.Time
	count int64
}

type MemoryFixedWindow struct {
	mu      sync.Mutex
	limit   int64
	window  time.Duration
	windows map[string]*window
}

func NewMemoryFixedWindow(limit int64, w time.Duration) *MemoryFixedWindow {
	return &MemoryFixedWindow{limit: limit, window: w, windows: map[string]*window{}}
}

func (m *MemoryFixedWindow) Allow(ctx context.Context, key string) (Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	w, ok := m.windows[key]
	if !ok || now.Sub(w.start) >= m.window {
		w = &window{start: now}
		m.windows[key] = w
	}
	if w.count >= m.limit {
		return Decision{Allowed: false, RetryAfter: m.window - now.Sub(w.start)}, nil
	}
	w.count++
	return Decision{Allowed: true, Remaining: m.limit - w.count}, nil
}
