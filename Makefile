verify:
	go test ./internal/limiter/ -count=1 -v -timeout 30m

verify-full:
	SEEDS=300 go test ./internal/limiter/ -count=1 -v -timeout 60m