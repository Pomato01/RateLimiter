package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Pomato01/ratelimiter/internal/limiter"
)

type fakeLimiter func(ctx context.Context, key string) (limiter.Decision, error)

func (f fakeLimiter) Allow(ctx context.Context, key string) (limiter.Decision, error) {
	return f(ctx, key)
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
}

func handlerFor(l limiter.Limiter, mode FailMode, m *Metrics) http.Handler {
	p := Policy{Name: "t", Limiter: l, Limit: 10}
	return RateLimit(Options{
		Resolve:  func(*http.Request) (string, Policy) { return "k", p },
		FailMode: mode,
		Metrics:  m,
	})(okHandler())
}

func do(h http.Handler, mut func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/api/hello", nil)
	if mut != nil {
		mut(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAllowedSetsHeaders(t *testing.T) {
	h := handlerFor(fakeLimiter(func(context.Context, string) (limiter.Decision, error) {
		return limiter.Decision{Allowed: true, Remaining: 7}, nil
	}), FailOpen, nil)
	rec := do(h, nil)
	if rec.Code != 200 {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-RateLimit-Limit"); got != "10" {
		t.Errorf("X-RateLimit-Limit = %q, want 10", got)
	}
	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "7" {
		t.Errorf("X-RateLimit-Remaining = %q, want 7", got)
	}
}

func TestDeniedReturns429WithRetryAfter(t *testing.T) {
	h := handlerFor(fakeLimiter(func(context.Context, string) (limiter.Decision, error) {
		return limiter.Decision{Allowed: false, RetryAfter: 1500 * time.Millisecond}, nil
	}), FailOpen, nil)
	rec := do(h, nil)
	if rec.Code != 429 {
		t.Fatalf("status %d, want 429", rec.Code)
	}
	// 1.5s must round UP to 2, never down to 1.
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want 2", got)
	}
}

func TestFailOpenLetsTrafficThrough(t *testing.T) {
	m := &Metrics{}
	h := handlerFor(fakeLimiter(func(context.Context, string) (limiter.Decision, error) {
		return limiter.Decision{}, errors.New("redis down")
	}), FailOpen, m)
	rec := do(h, nil)
	if rec.Code != 200 {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-RateLimit-Status") != "degraded" {
		t.Error("missing degraded header")
	}
	if m.FailedOpen.Load() != 1 || m.Errors.Load() != 1 {
		t.Errorf("metrics wrong: %+v", m)
	}
}

func TestFailClosedReturns503(t *testing.T) {
	m := &Metrics{}
	h := handlerFor(fakeLimiter(func(context.Context, string) (limiter.Decision, error) {
		return limiter.Decision{}, errors.New("redis down")
	}), FailClosed, m)
	rec := do(h, nil)
	if rec.Code != 503 {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if m.FailedClosed.Load() != 1 {
		t.Errorf("FailedClosed = %d, want 1", m.FailedClosed.Load())
	}
}

func TestTiersAndIPsAreIsolated(t *testing.T) {
	win := time.Minute
	free := Policy{Name: "free", Limiter: limiter.NewMemoryFixedWindow(2, win), Limit: 2}
	pro := Policy{Name: "pro", Limiter: limiter.NewMemoryFixedWindow(5, win), Limit: 5}
	anon := Policy{Name: "anon", Limiter: limiter.NewMemoryFixedWindow(1, win), Limit: 1}
	res := NewResolver(
		map[string]string{"f": "free", "p": "pro"},
		map[string]Policy{"free": free, "pro": pro},
		anon,
	)
	h := RateLimit(Options{Resolve: res})(okHandler())

	count := func(mut func(*http.Request), n int) (ok int) {
		for i := 0; i < n; i++ {
			if do(h, mut).Code == 200 {
				ok++
			}
		}
		return
	}
	withKey := func(k string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("X-API-Key", k) }
	}
	withIP := func(ip string) func(*http.Request) {
		return func(r *http.Request) { r.RemoteAddr = ip + ":1234" }
	}

	if got := count(withKey("f"), 10); got != 2 {
		t.Errorf("free tier admitted %d, want 2", got)
	}
	if got := count(withKey("p"), 10); got != 5 {
		t.Errorf("pro tier admitted %d, want 5", got)
	}
	if got := count(withIP("1.1.1.1"), 10); got != 1 {
		t.Errorf("anon IP 1.1.1.1 admitted %d, want 1", got)
	}
	if got := count(withIP("2.2.2.2"), 10); got != 1 {
		t.Errorf("anon IP 2.2.2.2 admitted %d, want 1 (separate bucket)", got)
	}
	if got := count(withKey("bogus"), 10); got != 0 {
		t.Errorf("unknown key shares the anon bucket with 127.0.0.1 or 192.0.2.1; got %d admitted", got)
	}
}
