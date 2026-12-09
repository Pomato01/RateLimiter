package limiter

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"testing"
	"time"
)

// SEED=42 replays one seed; SEEDS=300 runs seeds 1..300 (default 20).
func seedList() []int64 {
	if s := os.Getenv("SEED"); s != "" {
		n, _ := strconv.ParseInt(s, 10, 64)
		return []int64{n}
	}
	n := 20
	if s := os.Getenv("SEEDS"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	out := make([]int64, n)
	for i := range out {
		out[i] = int64(i + 1)
	}
	return out
}

func randomAdvance(rng *rand.Rand) int64 {
	switch p := rng.Intn(100); {
	case p < 50:
		return 0 // same-instant traffic
	case p < 80:
		return 1 + rng.Int63n(200)
	case p < 95:
		return 200 + rng.Int63n(2000)
	default:
		return rng.Int63n(3 * testWindow.Milliseconds()) // skip across windows
	}
}

func sameDecision(a, b Decision, tol time.Duration) bool {
	if a.Allowed != b.Allowed || a.Remaining != b.Remaining {
		return false
	}
	d := a.RetryAfter - b.RetryAfter
	if d < 0 {
		d = -d
	}
	return d <= tol
}

func TestDifferentialAgainstModel(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	const itersPerSeed = 1000
	const nKeys = 3
	seeds := seedList()

	for _, a := range algos {
		t.Run(a.name, func(t *testing.T) {
			var decisions, allowed, denied, mismatches int64
			for _, seed := range seeds {
				rng := rand.New(rand.NewSource(seed))
				now := baseTimeMs + rng.Int63n(1_000_000)
				l := a.build(c, func() int64 { return now })
				prefix := uniqueKey(fmt.Sprintf("%s:seed%d", a.name, seed))
				models := make([]model, nKeys)
				for i := range models {
					models[i] = a.model()
				}

				diverged := false
				for i := 0; i < itersPerSeed && !diverged; i++ {
					now += randomAdvance(rng)
					k := rng.Intn(nKeys)
					reps := 1
					if rng.Intn(50) == 0 {
						reps = 1 + rng.Intn(250) // burst at one instant
					}
					for r := 0; r < reps; r++ {
						got, err := l.Allow(ctx, fmt.Sprintf("%s:k%d", prefix, k))
						if err != nil {
							t.Fatalf("seed=%d: %v", seed, err)
						}
						want := models[k].Allow(now)
						decisions++
						if want.Allowed {
							allowed++
						} else {
							denied++
						}
						if !sameDecision(got, want, a.retryTol) {
							mismatches++
							t.Errorf("DIVERGENCE seed=%d iter=%d key=%d now=%d\n got=%+v\nwant=%+v\nreplay: SEED=%d go test ./internal/limiter -run 'TestDifferentialAgainstModel/%s' -v",
								seed, i, k, now, got, want, seed, a.name)
							diverged = true
							break
						}
					}
				}
			}
			totalDecisions.Add(decisions)
			totalViolations.Add(mismatches)
			if allowed == 0 || denied == 0 {
				t.Errorf("weak coverage: allowed=%d denied=%d (both must be > 0)", allowed, denied)
			}
			record(t, "differential/"+a.name, map[string]any{
				"seeds": len(seeds), "decisions": decisions, "allowed": allowed,
				"denied": denied, "mismatches": mismatches,
			})
		})
	}
}
