package worker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// synctest runs these tests with a clock that jumps ahead when everybody waits.

func TestAFailedRoundIsLoggedAndRepeated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		rounds := 0
		w := Start(slog.New(slog.NewTextHandler(&logs, nil)), Job{"broken", time.Second, func(context.Context) error {
			rounds++
			if rounds == 1 {
				panic("a bug")
			}
			return errors.New("no database")
		}})
		time.Sleep(2500 * time.Millisecond)
		if err := w.Stop(t.Context()); err != nil {
			t.Error(err)
		}
		if rounds != 3 {
			t.Errorf("%d rounds, want 3", rounds)
		}
		if text := logs.String(); !strings.Contains(text, "a bug") || !strings.Contains(text, "no database") {
			t.Errorf("a failure is missing in the log: %s", text)
		}
	})
}

func TestASlowJobDoesNotHoldUpAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rounds atomic.Int32
		w := Start(slog.New(slog.DiscardHandler),
			Job{"slow", time.Second, func(context.Context) error { time.Sleep(time.Minute); return nil }},
			Job{"quick", time.Second, func(context.Context) error { rounds.Add(1); return nil }})
		time.Sleep(10500 * time.Millisecond)
		if got := rounds.Load(); got != 11 {
			t.Errorf("%d rounds, want 11", got)
		}
		_ = w.Stop(t.Context())
	})
}

func TestAStopWaitsForTheCurrentRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var finished atomic.Bool
		w := Start(slog.New(slog.DiscardHandler), Job{"slow", time.Second, func(ctx context.Context) error {
			time.Sleep(5 * time.Second)
			finished.Store(ctx.Err() == nil)
			return nil
		}})
		time.Sleep(time.Second)
		if err := w.Stop(t.Context()); err != nil || !finished.Load() {
			t.Errorf("stopped before the round was finished, %v", err)
		}
	})
}

func TestARoundThatHangsIsCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := Start(slog.New(slog.DiscardHandler), Job{"hangs", time.Second, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}})
		time.Sleep(time.Second)
		grace, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		if err := w.Stop(grace); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v", err)
		}
	})
}
