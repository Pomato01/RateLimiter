package limiter

import (
	"math"
	"time"
)

type model interface {
	Allow(nowMs int64) Decision
}

func msDur(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// ---- Fixed window ----
type fwModel struct {
	limit, windowMs int64
	counts          map[int64]int64
}

func (m *fwModel) Allow(now int64) Decision {
	idx := now / m.windowMs
	m.counts[idx]++
	c := m.counts[idx]
	if c > m.limit {
		return Decision{false, 0, msDur((idx+1)*m.windowMs - now)}
	}
	return Decision{true, m.limit - c, 0}
}

// ---- Sliding window log ----
type swModel struct {
	limit, windowMs int64
	ts              []int64
}

func (m *swModel) Allow(now int64) Decision {
	cut := now - m.windowMs
	i := 0
	for i < len(m.ts) && m.ts[i] <= cut {
		i++
	}
	m.ts = m.ts[i:]
	count := int64(len(m.ts))
	if count < m.limit {
		m.ts = append(m.ts, now)
		return Decision{true, m.limit - count - 1, 0}
	}
	return Decision{false, 0, msDur(m.ts[0] + m.windowMs - now)}
}

// ---- Token bucket ----
type tbModel struct {
	capacity, rate float64
	tokens         float64
	ts             int64
	init           bool
}

func (m *tbModel) Allow(now int64) Decision {
	if !m.init {
		m.tokens, m.ts, m.init = m.capacity, now, true
	}
	elapsed := now - m.ts
	if elapsed < 0 {
		elapsed = 0
	}
	m.tokens = math.Min(m.capacity, m.tokens+float64(elapsed)*m.rate/1000)
	allowed := false
	var retry int64
	if m.tokens >= 1 {
		m.tokens--
		allowed = true
	} else {
		retry = int64(math.Ceil((1 - m.tokens) * 1000 / m.rate))
	}
	m.ts = now
	return Decision{allowed, int64(math.Floor(m.tokens)), msDur(retry)}
}
