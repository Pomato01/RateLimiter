package limiter

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	testLimit    = 100
	testWindow   = 5 * time.Second
	testRefillPS = 2.0
	baseTimeMs   = int64(1_700_000_000_000)
)

var (
	totalDecisions  atomic.Int64
	totalViolations atomic.Int64
	recMu           sync.Mutex
	keySeq          atomic.Int64
)

func resultsPath(name string) string { return filepath.Join("..", "..", "results", name) }

// TestMain prints and saves one headline number: decisions verified, violations found.
func TestMain(m *testing.M) {
	_ = os.MkdirAll(resultsPath(""), 0o755)
	_ = os.Remove(resultsPath("correctness.jsonl"))
	code := m.Run()
	s := map[string]int64{
		"decisions_verified": totalDecisions.Load(),
		"violations":         totalViolations.Load(),
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	_ = os.WriteFile(resultsPath("summary.json"), b, 0o644)
	fmt.Printf("\nVERIFIED: %d limiter decisions, %d violations\n", s["decisions_verified"], s["violations"])
	os.Exit(code)
}

func testClient(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	c := redis.NewClient(&redis.Options{Addr: addr, PoolSize: 200})
	if err := c.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("redis not reachable at %s (is docker compose up?): %v", addr, err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func uniqueKey(name string) string {
	return fmt.Sprintf("test:%d:%d:%s", time.Now().UnixNano(), keySeq.Add(1), name)
}

// record appends one JSON line to results/correctness.jsonl.
func record(t *testing.T, name string, fields map[string]any) {
	t.Helper()
	fields["test"] = name
	b, _ := json.Marshal(fields)
	t.Logf("%s", b)
	recMu.Lock()
	defer recMu.Unlock()
	f, err := os.OpenFile(resultsPath("correctness.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Logf("could not write results: %v", err)
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}

// algo bundles everything a test needs to treat all three limiters uniformly.
type algo struct {
	name       string
	build      func(c *redis.Client, clk Clock) Limiter
	model      func() model
	retryTol   time.Duration
	bound      func(elapsed time.Duration) int64 // max legal admissions over `elapsed` from one key
	burstAdmit int64                             // expected admissions for the boundary-burst test
}

func windowBound(e time.Duration) int64 {
	n := int64(math.Ceil(float64(e) / float64(testWindow)))
	if n < 1 {
		n = 1
	}
	return testLimit * n
}

var algos = []algo{
	{
		name: "fixed_window",
		build: func(c *redis.Client, clk Clock) Limiter {
			l := NewRedisFixedWindow(c, testLimit, testWindow)
			l.Clock = clk
			return l
		},
		model: func() model {
			return &fwModel{limit: testLimit, windowMs: testWindow.Milliseconds(), counts: map[int64]int64{}}
		},
		bound:      windowBound,
		burstAdmit: 2 * testLimit,
	},
	{
		name: "sliding_window",
		build: func(c *redis.Client, clk Clock) Limiter {
			l := NewRedisSlidingWindow(c, testLimit, testWindow)
			l.Clock = clk
			return l
		},
		model:      func() model { return &swModel{limit: testLimit, windowMs: testWindow.Milliseconds()} },
		bound:      windowBound,
		burstAdmit: testLimit,
	},
	{
		name: "token_bucket",
		build: func(c *redis.Client, clk Clock) Limiter {
			l := NewRedisTokenBucket(c, testLimit, testRefillPS)
			l.Clock = clk
			return l
		},
		model:    func() model { return &tbModel{capacity: testLimit, rate: testRefillPS} },
		retryTol: time.Millisecond,
		bound: func(e time.Duration) int64 {
			return testLimit + int64(math.Floor(testRefillPS*e.Seconds())) + 1
		},
		burstAdmit: testLimit,
	},
}

// alignToWindow sleeps (using Redis's clock) until just after the next window
// boundary, so a fixed-window run can't legally straddle two windows.
func alignToWindow(t *testing.T, c *redis.Client, w time.Duration) {
	t.Helper()
	now, err := c.Time(context.Background()).Result()
	if err != nil {
		t.Fatal(err)
	}
	wm := w.Milliseconds()
	next := (now.UnixMilli()/wm + 1) * wm
	time.Sleep(time.Duration(next-now.UnixMilli()+100) * time.Millisecond)
}
