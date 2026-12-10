package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestExponential(t *testing.T) {
	t.Parallel()
	backoff := Exponential(time.Minute, time.Hour)
	for attempts, want := range map[int]time.Duration{
		0: time.Minute, 1: time.Minute, 2: 2 * time.Minute, 3: 4 * time.Minute, 7: time.Hour, 8: time.Hour, 1000: time.Hour,
	} {
		if got := backoff(attempts); got != want {
			t.Errorf("backoff(%d) = %s, want %s", attempts, got, want)
		}
	}
}

func TestTickKey(t *testing.T) {
	t.Parallel()
	tick := time.Date(2026, 12, 9, 10, 30, 0, 0, time.FixedZone("CET", 3600))
	if got := TickKey("digest", tick); got != "digest@2026-12-09T09:30:00Z" {
		t.Errorf("TickKey = %q", got)
	}
}

func TestPermanentAndFinal(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("sending: %w", Permanent(errors.New("invalid to")))
	if !errors.As(err, &permanent{}) {
		t.Error("a wrapped Permanent error isn't permanent")
	}
	if errors.As(errors.New("timeout"), &permanent{}) {
		t.Error("a plain error is permanent")
	}
	if (Claimed{Attempts: 2, MaxAttempts: 3}).Final() || !(Claimed{Attempts: 3, MaxAttempts: 3}).Final() {
		t.Error("Final is the attempt that uses up MaxAttempts")
	}
}

func TestHandleRefusesAHandlerWithoutATimeout(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("a handler without a Timeout was accepted")
		}
	}()
	New(nil).Handle("untimed", Handler{MaxAttempts: 1, Backoff: Exponential(time.Minute, time.Hour),
		Run: func(ctx context.Context, job Claimed) error { return nil }})
}
