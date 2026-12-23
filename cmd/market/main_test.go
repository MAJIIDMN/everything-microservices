package main

import (
	"context"
	"io"
	"testing"
	"time"
)

const tokenSecret = "only for tests, 32 bytes or more"

func TestAStopEndsTheProcessWithoutAnError(t *testing.T) {
	env := map[string]string{
		"MARKET_ADDRESS":        "127.0.0.1:0",
		"MARKET_DATABASE_URL":   "postgres://nobody@127.0.0.1:1/none",
		"MARKET_TOKEN_SECRET":   tokenSecret,
		"MARKET_PROVIDER_URL":   "http://127.0.0.1:1",
		"MARKET_WEBHOOK_SECRET": "also only for tests, 32 bytes or more",
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, nil, func(name string) string { return env[name] }, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("still running 5 seconds after the stop")
	}
}
