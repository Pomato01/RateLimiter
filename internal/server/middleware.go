package server

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Pomato01/ratelimiter/internal/limiter"
)

type FailMode int

const (
	FailOpen   FailMode = iota // Redis down: let traffic through
	FailClosed                 // Redis down: reject with 503
)

// Policy is one rate-limit tier. Limit is only used for the
// X-RateLimit-Limit header; it must match the limiter's configured limit.
type Policy struct {
	Name    string
	Limiter limiter.Limiter
	Limit   int64
}

// Resolver picks the rate-limit key and policy for a request.
type Resolver func(r *http.Request) (key string, p Policy)

type Metrics struct {
	Allowed      atomic.Int64
	Denied       atomic.Int64
	Errors       atomic.Int64
	FailedOpen   atomic.Int64
	FailedClosed atomic.Int64
}

func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]int64{
			"allowed":       m.Allowed.Load(),
			"denied":        m.Denied.Load(),
			"errors":        m.Errors.Load(),
			"failed_open":   m.FailedOpen.Load(),
			"failed_closed": m.FailedClosed.Load(),
		})
	})
}

type Options struct {
	Resolve  Resolver
	FailMode FailMode
	Timeout  time.Duration // per-request budget for the limiter call
	Metrics  *Metrics
}

func RateLimit(o Options) func(http.Handler) http.Handler {
	if o.Timeout == 0 {
		o.Timeout = 100 * time.Millisecond
	}
	if o.Metrics == nil {
		o.Metrics = &Metrics{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key, p := o.Resolve(r)

			ctx, cancel := context.WithTimeout(r.Context(), o.Timeout)
			defer cancel()
			// Prefix with the tier name so tiers never share counters.
			d, err := p.Limiter.Allow(ctx, p.Name+":"+key)

			if err != nil {
				o.Metrics.Errors.Add(1)
				if o.FailMode == FailOpen {
					o.Metrics.FailedOpen.Add(1)
					w.Header().Set("X-RateLimit-Status", "degraded")
					next.ServeHTTP(w, r)
					return
				}
				o.Metrics.FailedClosed.Add(1)
				w.Header().Set("Retry-After", "1")
				writeJSON(w, http.StatusServiceUnavailable,
					map[string]string{"error": "rate limiter unavailable"})
				return
			}

			w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(p.Limit, 10))
			w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(d.Remaining, 10))

			if !d.Allowed {
				o.Metrics.Denied.Add(1)
				secs := retrySeconds(d.RetryAfter)
				w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"error":       "rate limit exceeded",
					"retry_after": secs,
				})
				return
			}
			o.Metrics.Allowed.Add(1)
			next.ServeHTTP(w, r)
		})
	}
}

func retrySeconds(d time.Duration) int64 {
	s := int64(math.Ceil(d.Seconds()))
	if s < 1 {
		s = 1
	}
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
