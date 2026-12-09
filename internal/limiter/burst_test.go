package limiter

import (
	"context"
	"testing"
)

// L requests 1ms before a window boundary, then L more exactly at it.
func TestBoundaryBurst(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	w := testWindow.Milliseconds()
	boundary := (baseTimeMs/w + 1) * w

	for _, a := range algos {
		t.Run(a.name, func(t *testing.T) {
			now := boundary - 1
			l := a.build(c, func() int64 { return now })
			key := uniqueKey(a.name)

			var admitted int64
			for phase := 0; phase < 2; phase++ {
				for i := 0; i < testLimit; i++ {
					d, err := l.Allow(ctx, key)
					if err != nil {
						t.Fatal(err)
					}
					if d.Allowed {
						admitted++
					}
				}
				now = boundary
			}

			totalDecisions.Add(2 * testLimit)
			if admitted != a.burstAdmit {
				totalViolations.Add(1)
				t.Errorf("admitted %d across boundary, want %d", admitted, a.burstAdmit)
			}
			record(t, "boundary_burst/"+a.name, map[string]any{
				"limit": testLimit, "span_ms": 1, "admitted": admitted,
				"burst_factor": float64(admitted) / testLimit,
			})
		})
	}
}
