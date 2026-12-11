# RateLimiter

A Redis-backed rate limiter in Go. It implements three algorithms behind one interface, uses Lua scripts for access algorithms, and ships as HTTP middleware with per-API-key tiers, `429`/`Retry-After` handling, and a configurable fail-open/fail-closed policy.

## Architecture

```
client ──HTTP──▶ middleware ──▶ Resolver ──▶ Policy (tier) ──▶ Limiter.Allow()
                     │                                              │
                     │                                    Redis Lua script (atomic)
                     ▼                                              │
              200 / 429 / 503  ◀──────────── Decision{Allowed, Remaining, RetryAfter}
```

```
cmd/server/          HTTP service entrypoint (config via environment variables)
internal/limiter/    Limiter interface, in-memory reference, Redis implementations
  scripts/           fixed_window.lua, sliding_window.lua, token_bucket.lua
internal/server/     Rate limit middleware, key/tier resolver, metrics
bench/               k6 load script and PowerShell sweep runner
results/             Correctness and benchmark outputs
docker-compose.yml   Local Redis
```

## Algorithms

| | Fixed window | Sliding window log | Token bucket |
|---|---|---|---|
| Redis structure | counter per window index | sorted set of timestamps | hash (`tokens`, `ts`) |
| Memory per key | O(1) | O(limit) | O(1) |
| Boundary burst | up to 2x limit | none | none |
| Burst behavior | hard cap per window | hard cap per rolling window | allows bursts up to capacity, then steady refill |
| Retry-After | time to next window | time until oldest entry expires | time until one token refills |

- **Fixed window** uses aligned windows: the key includes `floor(now / window)`. Cheapest option, but a client can send `limit` requests just before a boundary and `limit` more just after, sending 2 * `limit`' in an instant.
- **Sliding window log** stores a timestamp per admitted request and evicts old ones. Requires more memory with an increased limit
- **Token bucket** refills continuously at a fixed rate up to a capacity. The Lua script computes the refill from the elapsed time since the last call.

## Correctness

Tests run against a real Redis (not a mock), because the thing being verified is the Lua scripts.

| Test | What it checks | Result |
|---|---|---|
| Exact admission | N concurrent clients, all requests at one frozen instant, so the answer must be exactly limit | 0 violations, all 3 algorithms, up to 500 clients |
| Real-clock concurrency | Production path (Redis `TIME`) under load, admissions bounded by what is legal for the elapsed time | 0 over-admissions |
| Differential | Seeded random traffic (bursts, idle gaps, window skips, multiple keys) compared decision-by-decision with a Go reference model | 3,301,077 decisions, 0 divergences (`SEEDS=300`) |
| Boundary burst | `limit` requests 1 ms before a window edge, `limit` more at the edge | Fixed window admitted 200 (2.0x); sliding window and token bucket admitted 100 |
| HTTP end to end | 200 concurrent HTTP clients, 1,000 requests, limit 100 | Exactly 100 x `200`, 900 x `429` |
| Redis outage | Middleware behavior with Redis unreachable | Fail open served 50/50 requests; fail closed returned `503` |

**Injectable clock.** Each limiter has an optional `Clock`. In production it is `nil` and the Lua script uses Redis `TIME`. Tests inject a virtual clock so runs are fast, deterministic, and exactly replayable from a seed.

**Replaying a failure:**

```powershell
$env:SEED=42; go test ./internal/limiter -run 'TestDifferentialAgainstModel/fixed_window' -v
```

## Failure behavior

If a limiter call errors or exceeds its 100 ms budget:

- **Fail open** (default): the request is served with `X-RateLimit-Status: degraded`.
- **Fail closed** (`FAIL_MODE=closed`): the request gets `503` with `Retry-After: 1`.

Fail open keeps a limiter outage from becoming a full outage. Fail closed is the safer choice for endpoints like login, where losing brute-force protection is worse than downtime.

**Outage latency fix.** By default go-redis retries failed dials 5 times with 100 ms between attempts, which made every request spend its whole timeout on a dead Redis. Setting `MaxRetries: -1`, `DialerRetries: 1`, and `DialerRetryTimeout: 1ms` cut 50 requests against a dead Redis from 5.08 s to 17 ms (about 100 ms to under 1 ms per request).

## HTTP service

```powershell
docker compose up -d
go run ./cmd/server
curl.exe -i http://localhost:8080/api/hello
curl.exe -i -H "X-API-Key: pro-key-1" http://localhost:8080/api/hello
curl.exe http://localhost:8080/metrics
```

| Variable | Default | Meaning |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | Listen address |
| `ALGO` | `sliding` | `fixed`, `sliding`, or `token` |
| `FAIL_MODE` | `open` | `open` or `closed` |
| `REDIS_ADDR` | `localhost:6379` | Redis address |
| `ANON_LIMIT` / `FREE_LIMIT` / `PRO_LIMIT` | 20 / 100 / 1000 | Requests per window by tier |
| `WINDOW_SEC` | 60 | Window length in seconds |
| `POOL_SIZE` | 100 | Redis connection pool size |

- Demo API keys: `free-key-1` (free tier), `pro-key-1` (pro tier). Requests without a valid key are limited per client IP.
- Responses include `X-RateLimit-Limit` and `X-RateLimit-Remaining`. `429` responses include `Retry-After`, rounded up to whole seconds.
- Client IP uses `RemoteAddr` only. `X-Forwarded-For` is ignored because it is spoofable unless you sit behind a trusted proxy.
- `/metrics` and `/healthz` are outside the limiter, so health checks never consume quota.

## Running the tests

```powershell
docker compose up -d
go test ./... -count=1                                   # fast run
go test ./internal/limiter/ -count=1 -v -timeout 30m     # prints the VERIFIED summary line
$env:SEEDS=300; go test ./internal/limiter/ -count=1 -v -timeout 60m   # full randomized run
```

The limiter tests end with a line like `VERIFIED: 3301077 limiter decisions, 0 violations`, and write per-test details to `results/correctness.jsonl`.

## Benchmarks

Tool: [k6](https://k6.io). Closed-loop clients (each sends its next request after the previous one returns). 15 seconds per run, 10-second rate limit window, server in fail-closed mode, Redis pool size 600.

- **allow:** 1,000 distinct keys, limit effectively unlimited (cost of the allow path).
- **deny:** one hot key, limit 1 (cost of the deny path).

**Environment:** `[CPU model, cores, RAM, OS]`. k6, the Go server, and Redis (Docker Desktop) all ran on this one machine, so these are relative numbers, not capacity claims.

| Scenario | Algorithm | Clients | Req/s | p99 (ms) | 200 | 429 | Errors |
|---|---|---:|---:|---:|---:|---:|---:|
| allow | fixed | 10 | 5976 | 4.38 | 89646 | 0 | 0 |
| allow | fixed | 100 | 8692 | 36.68 | 130372 | 0 | 54 |
| allow | fixed | 500 | 8347 | 302.61 | 34834 | 0 | 91555 |
| allow | sliding | 10 | 5547 | 4.46 | 83215 | 0 | 0 |
| allow | sliding | 100 | 7854 | 37.68 | 117870 | 0 | 0 |
| allow | sliding | 500 | 8403 | 299.30 | 46108 | 0 | 82316 |
| allow | token | 10 | 5876 | 4.04 | 88149 | 0 | 0 |
| allow | token | 100 | 7688 | 39.84 | 115410 | 0 | 0 |
| allow | token | 500 | 7927 | 323.16 | 43555 | 0 | 76178 |
| deny | fixed | 10 | 6041 | 4.04 | 2 | 90625 | 0 |
| deny | fixed | 100 | 8056 | 35.75 | 3 | 120849 | 48 |
| deny | fixed | 500 | 7963 | 333.31 | 3 | 50918 | 69931 |
| deny | sliding | 10 | 5534 | 4.54 | 2 | 83037 | 0 |
| deny | sliding | 100 | 7784 | 39.11 | 2 | 116399 | 433 |
| deny | sliding | 500 | 8711 | 211.06 | 2 | 60115 | 73458 |
| deny | token | 10 | 5860 | 4.18 | 2 | 87900 | 0 |
| deny | token | 100 | 8053 | 35.00 | 2 | 120829 | 0 |
| deny | token | 500 | 7643 | 220.61 | 2 | 52547 | 62625 |

**Reading the results**

- At 10 and 100 clients the service sustained roughly 5.5-6k req/s (p99 about 4 ms) and 7.7-8.7k req/s (p99 35-40 ms) respectively.
- The three algorithms landed within about 12% of each other at 100 clients. Throughput plateaus around 8k req/s regardless of algorithm, which suggests the shared machine, not the Lua scripts, is the bottleneck. Differences between algorithms at this scale should be treated as noise.
- In the deny scenario each run admitted only 2-3 requests with limit 1, matching what the window math predicts, so every deny run doubles as an end-to-end correctness check.
- **500 clients is an overload result.** 60-70% of requests failed, and failed requests return quickly, which inflates the req/s column. Successful throughput at 500 clients was lower than at 100. The most likely cause is that limiter calls exceeded the 100 ms timeout and fail-closed mode shed them as `503`s; this has not been isolated from client-side connection limits yet.
- p99 rises with client count because the test is closed-loop (latency is roughly clients divided by throughput).

Reproduce with `.\bench\run.ps1` (PowerShell; requires k6 and Docker). Results are written to `results/bench.csv` and `results/bench.md`.

## Design decisions

- **Lua scripts over `MULTI`/`WATCH`.** A script runs atomically on the server in one round trip. `WATCH` would require optimistic retries under contention.
- **Redis `TIME` over the app server clock.** One shared time source avoids inconsistent decisions when app servers' clocks drift.
- **Sorted set for the sliding window.** Exact, at the cost of O(limit) memory per key. A sliding window counter (two fixed windows weighted by overlap) would trade accuracy for O(1) memory.
- **Short timeout and no hidden retries.** A slow Redis should not add seconds to every request. The fail mode decides what happens instead.
- **Tier name prefixes every key,** so tiers never share counters.

## Limitations and future work

- Single Redis instance; no Redis Cluster or replication handling. Lua scripts here touch one key, which would make cluster support straightforward.
- No circuit breaker: during an outage each request still attempts a Redis call before failing open or closed.
- Fail mode is global, not per policy.
- Demo API keys are hardcoded. A real deployment would load them from a store.
- Benchmark numbers come from one machine running the load generator, server, and Redis together.
- The 500-client overload behavior has not been fully characterized (for example, by raising the limiter timeout).