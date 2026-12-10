package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Pomato01/ratelimiter/internal/limiter"
	"github.com/Pomato01/ratelimiter/internal/server"
	"github.com/redis/go-redis/v9"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int64) int64 {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

func main() {
	listen := env("LISTEN_ADDR", ":8080")
	algo := env("ALGO", "sliding") // fixed | sliding | token
	window := time.Duration(envInt("WINDOW_SEC", 60)) * time.Second

	mode := server.FailOpen
	if strings.EqualFold(env("FAIL_MODE", "open"), "closed") {
		mode = server.FailClosed
	}

	client := redis.NewClient(&redis.Options{
		Addr:         env("REDIS_ADDR", "localhost:6379"),
		PoolSize:     int(envInt("POOL_SIZE", 100)),
		DialTimeout:  200 * time.Millisecond,
		ReadTimeout:  100 * time.Millisecond,
		WriteTimeout: 100 * time.Millisecond,
		MaxRetries:   -1, // no hidden retries
	})
	defer client.Close()

	if err := client.Ping(context.Background()).Err(); err != nil {
		log.Printf("WARNING: redis unreachable at startup (%v); fail mode = %s", err, env("FAIL_MODE", "open"))
	}

	mk := func(limit int64) limiter.Limiter {
		switch algo {
		case "fixed":
			return limiter.NewRedisFixedWindow(client, limit, window)
		case "sliding":
			return limiter.NewRedisSlidingWindow(client, limit, window)
		case "token":
			return limiter.NewRedisTokenBucket(client, limit, float64(limit)/window.Seconds())
		}
		log.Fatalf("unknown ALGO %q (use fixed, sliding, or token)", algo)
		return nil
	}

	anonLimit := envInt("ANON_LIMIT", 20)
	freeLimit := envInt("FREE_LIMIT", 100)
	proLimit := envInt("PRO_LIMIT", 1000)

	tiers := map[string]server.Policy{
		"free": {Name: "free", Limiter: mk(freeLimit), Limit: freeLimit},
		"pro":  {Name: "pro", Limiter: mk(proLimit), Limit: proLimit},
	}
	anon := server.Policy{Name: "anon", Limiter: mk(anonLimit), Limit: anonLimit}
	apiKeys := map[string]string{"free-key-1": "free", "pro-key-1": "pro"} // demo keys
	resolve := server.NewResolver(apiKeys, tiers, anon)

	if benchLimit := envInt("BENCH_LIMIT", 0); benchLimit > 0 {
		bench := server.Policy{Name: "bench", Limiter: mk(benchLimit), Limit: benchLimit}
		base := resolve
		resolve = func(r *http.Request) (string, server.Policy) {
			if k := r.Header.Get("X-Bench-Key"); k != "" {
				return k, bench
			}
			return base(r)
		}
	}

	metrics := &server.Metrics{}
	limit := server.RateLimit(server.Options{
		Resolve:  resolve,
		FailMode: mode,
		Timeout:  100 * time.Millisecond,
		Metrics:  metrics,
	})

	api := http.NewServeMux()
	api.HandleFunc("/api/hello", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "hello"})
	})

	mux := http.NewServeMux()
	mux.Handle("/api/", limit(api)) // rate limited
	mux.Handle("/metrics", metrics.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })

	srv := &http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sc)
	}()

	log.Printf("listening on %s algo=%s fail=%s limits anon=%d free=%d pro=%d",
		listen, algo, env("FAIL_MODE", "open"), anonLimit, freeLimit, proLimit)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
