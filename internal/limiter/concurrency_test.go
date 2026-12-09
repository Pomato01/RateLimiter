package limiter

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var clientLevels = []int{10, 100, 500}

const perClient = 50

type hammerResult struct {
	admitted, total, errs int64
	elapsed               time.Duration
}

// hammer launches `clients` goroutines released simultaneously, each sending
// perClient requests against the same key.
func hammer(l Limiter, key string, clients int) hammerResult {
	var admitted, errs atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < perClient; j++ {
				d, err := l.Allow(context.Background(), key)
				if err != nil {
					errs.Add(1)
					continue
				}
				if d.Allowed {
					admitted.Add(1)
				}
			}
		}()
	}
	t0 := time.Now()
	close(start)
	wg.Wait()
	return hammerResult{admitted.Load(), int64(clients * perClient), errs.Load(), time.Since(t0)}
}

// Virtual clock: every request arrives at the same instant, so the correct
// answer is EXACT. Over-admission and under-admission both count as violations.
func TestConcurrency_ExactAdmission(t *testing.T) {
	c := testClient(t)
	frozen := func() int64 { return baseTimeMs }
	for _, a := range algos {
		for _, clients := range clientLevels {
			t.Run(fmt.Sprintf("%s/%d_clients", a.name, clients), func(t *testing.T) {
				res := hammer(a.build(c, frozen), uniqueKey(a.name), clients)
				diff := res.admitted - testLimit
				if diff < 0 {
					diff = -diff
				}
				totalDecisions.Add(res.total)
				totalViolations.Add(diff)
				if res.errs > 0 {
					t.Errorf("%d request errors", res.errs)
				}
				if diff != 0 {
					t.Errorf("admitted %d, want exactly %d", res.admitted, testLimit)
				}
				record(t, "concurrency_exact/"+a.name, map[string]any{
					"clients": clients, "requests": res.total, "limit": testLimit,
					"admitted": res.admitted, "violations": diff,
				})
			})
		}
	}
}

// Real clock (Redis TIME): exercises the production path. Admissions are
// bounded by what the algorithm legally allows over the measured elapsed time.
func TestConcurrency_RealClockBound(t *testing.T) {
	c := testClient(t)
	for _, a := range algos {
		for _, clients := range clientLevels {
			t.Run(fmt.Sprintf("%s/%d_clients", a.name, clients), func(t *testing.T) {
				if a.name == "fixed_window" {
					alignToWindow(t, c, testWindow)
				}
				res := hammer(a.build(c, nil), uniqueKey(a.name), clients)
				bound := a.bound(res.elapsed + 250*time.Millisecond)
				over := res.admitted - bound
				if over < 0 {
					over = 0
				}
				totalDecisions.Add(res.total)
				totalViolations.Add(over)
				if res.errs > 0 {
					t.Errorf("%d request errors", res.errs)
				}
				if over > 0 {
					t.Errorf("admitted %d, legal bound %d", res.admitted, bound)
				}
				record(t, "concurrency_realclock/"+a.name, map[string]any{
					"clients": clients, "requests": res.total, "admitted": res.admitted,
					"legal_bound": bound, "over_admissions": over,
					"elapsed_ms":  res.elapsed.Milliseconds(),
					"req_per_sec": int64(float64(res.total) / res.elapsed.Seconds()),
				})
			})
		}
	}
}
