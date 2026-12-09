package main

import (
	"context"
	"fmt"
	"time"

	"github.com/Pomato01/ratelimiter/internal/limiter"
	"github.com/redis/go-redis/v9"
)

func main() {
	ctx := context.Background()
	client := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	if err := client.Ping(ctx).Err(); err != nil {
		panic(err)
	}

	l := limiter.NewRedisFixedWindow(client, 10, 10*time.Second)
	// Swap in NewRedisTokenBucket(client, 10, 1) or NewRedisSlidingWindow(client, 10, 10*time.Second)

	for i := 1; i <= 20; i++ {
		d, err := l.Allow(ctx, "user1")
		if err != nil {
			panic(err)
		}
		fmt.Printf("req %2d: allowed=%v remaining=%d retryAfter=%v\n",
			i, d.Allowed, d.Remaining, d.RetryAfter)
	}
}
