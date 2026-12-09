package limiter

import (
	"context"
	_ "embed"
	"fmt"
	"math/rand"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed scripts/fixed_window.lua
var fixedWindowSrc string

//go:embed scripts/token_bucket.lua
var tokenBucketSrc string

//go:embed scripts/sliding_window.lua
var slidingWindowSrc string

// parse converts the script's {allowed, remaining, retry_ms} reply.
func parse(res []interface{}) Decision {
	return Decision{
		Allowed:    res[0].(int64) == 1,
		Remaining:  res[1].(int64),
		RetryAfter: time.Duration(res[2].(int64)) * time.Millisecond,
	}
}

// ---- Fixed window ----
type RedisFixedWindow struct {
	client *redis.Client
	script *redis.Script
	limit  int64
	window time.Duration
}

func NewRedisFixedWindow(c *redis.Client, limit int64, w time.Duration) *RedisFixedWindow {
	return &RedisFixedWindow{c, redis.NewScript(fixedWindowSrc), limit, w}
}

func (r *RedisFixedWindow) Allow(ctx context.Context, key string) (Decision, error) {
	res, err := r.script.Run(ctx, r.client, []string{"fw:" + key},
		r.limit, r.window.Milliseconds()).Slice()
	if err != nil {
		return Decision{}, err
	}
	return parse(res), nil
}

// ---- Token bucket ----
type RedisTokenBucket struct {
	client       *redis.Client
	script       *redis.Script
	capacity     int64
	refillPerSec float64
}

func NewRedisTokenBucket(c *redis.Client, capacity int64, refillPerSec float64) *RedisTokenBucket {
	return &RedisTokenBucket{c, redis.NewScript(tokenBucketSrc), capacity, refillPerSec}
}

func (r *RedisTokenBucket) Allow(ctx context.Context, key string) (Decision, error) {
	res, err := r.script.Run(ctx, r.client, []string{"tb:" + key},
		r.capacity, r.refillPerSec).Slice()
	if err != nil {
		return Decision{}, err
	}
	return parse(res), nil
}

// ---- Sliding window log ----
type RedisSlidingWindow struct {
	client *redis.Client
	script *redis.Script
	limit  int64
	window time.Duration
}

func NewRedisSlidingWindow(c *redis.Client, limit int64, w time.Duration) *RedisSlidingWindow {
	return &RedisSlidingWindow{c, redis.NewScript(slidingWindowSrc), limit, w}
}

func (r *RedisSlidingWindow) Allow(ctx context.Context, key string) (Decision, error) {
	// Each request needs a unique sorted-set member.
	member := fmt.Sprintf("%d-%d", time.Now().UnixNano(), rand.Int63())
	res, err := r.script.Run(ctx, r.client, []string{"sw:" + key},
		r.limit, r.window.Milliseconds(), member).Slice()
	if err != nil {
		return Decision{}, err
	}
	return parse(res), nil
}
