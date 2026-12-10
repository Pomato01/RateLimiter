package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Pomato01/ratelimiter/internal/limiter"
	"github.com/redis/go-redis/v9"
)

func redisClient(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	c := redis.NewClient(&redis.Options{Addr: addr, PoolSize: 200})
	if err := c.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("redis not reachable at %s: %v", addr, err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// End to end: real HTTP, real Redis, 200 concurrent clients, limit 100.
// Exactly 100 requests must get 200 and every other one must get 429.
func TestHTTP_ExactAdmissionUnderConcurrency(t *testing.T) {
	c := redisClient(t)
	key := fmt.Sprintf("http-it-%d", time.Now().UnixNano())
	p := Policy{Name: "it", Limiter: limiter.NewRedisSlidingWindow(c, 100, time.Minute), Limit: 100}
	m := &Metrics{}
	h := RateLimit(Options{
		Resolve: func(*http.Request) (string, Policy) { return key, p },
		Timeout: 2 * time.Second,
		Metrics: m,
	})(okHandler())
	srv := httptest.NewServer(h)
	defer srv.Close()

	const clients, perClient = 200, 5
	hc := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: clients}}
	var ok, limited, other atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perClient; j++ {
				resp, err := hc.Get(srv.URL)
				if err != nil {
					other.Add(1)
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				switch resp.StatusCode {
				case 200:
					ok.Add(1)
				case 429:
					limited.Add(1)
				default:
					other.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	t.Logf("HTTP result: clients=%d requests=%d 200=%d 429=%d other=%d",
		clients, clients*perClient, ok.Load(), limited.Load(), other.Load())
	if ok.Load() != 100 || limited.Load() != clients*perClient-100 || other.Load() != 0 {
		t.Errorf("want 100 x 200 and %d x 429, got %d x 200, %d x 429, %d other",
			clients*perClient-100, ok.Load(), limited.Load(), other.Load())
	}
}

func deadRedis() *redis.Client {
	// Nothing listens on port 1, so every call fails fast.
	return redis.NewClient(&redis.Options{
		Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond,
		ReadTimeout: 100 * time.Millisecond, MaxRetries: -1, DialerRetries: 1,
		DialerRetryTimeout: time.Millisecond,
	})
}

func TestRedisDown_FailOpen(t *testing.T) {
	c := deadRedis()
	defer c.Close()
	m := &Metrics{}
	h := handlerFor(limiter.NewRedisFixedWindow(c, 10, time.Minute), FailOpen, m)

	start := time.Now()
	const n = 50
	passed := 0
	for i := 0; i < n; i++ {
		if do(h, nil).Code == 200 {
			passed++
		}
	}
	t.Logf("redis down, fail-open: %d/%d requests served in %v", passed, n, time.Since(start))
	if passed != n {
		t.Errorf("served %d/%d, want all", passed, n)
	}
}

func TestRedisDown_FailClosed(t *testing.T) {
	c := deadRedis()
	defer c.Close()
	h := handlerFor(limiter.NewRedisFixedWindow(c, 10, time.Minute), FailClosed, nil)

	start := time.Now()
	rec := do(h, nil)
	if rec.Code != 503 {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v to fail; timeouts are not working", d)
	}
}
