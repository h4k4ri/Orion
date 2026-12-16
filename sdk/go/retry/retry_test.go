package retry

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestDoReturnsImmediatelyOnSuccess(t *testing.T) {
	calls := 0
	err := Do(context.Background(), DefaultConfig, func() error {
		calls++
		return nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("unexpected result err=%v calls=%d", err, calls)
	}
}

func TestDoDoesNotRetryPermanentErrors(t *testing.T) {
	calls := 0
	permanent := errors.New("permanent failure")
	err := Do(context.Background(), DefaultConfig, func() error {
		calls++
		return permanent
	})
	if !errors.Is(err, permanent) || calls != 1 {
		t.Fatalf("unexpected result err=%v calls=%d", err, calls)
	}
}

func TestDoRetriesTransientErrors(t *testing.T) {
	calls := 0
	cfg := Config{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, Multiplier: 2}
	err := Do(context.Background(), cfg, func() error {
		calls++
		if calls < 3 {
			return status.Error(codes.Unavailable, "try again")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("unexpected result err=%v calls=%d", err, calls)
	}
}

func TestDoExhaustsAttempts(t *testing.T) {
	calls := 0
	cfg := Config{MaxAttempts: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond, Multiplier: 1}
	err := Do(context.Background(), cfg, func() error {
		calls++
		return status.Error(codes.Unavailable, "down")
	})
	if err == nil || !strings.Contains(err.Error(), "retry exhausted after 2 attempts") {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 2 {
		t.Fatalf("unexpected call count %d", calls)
	}
}

func TestDoStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := Do(ctx, Config{MaxAttempts: 5, InitialDelay: time.Millisecond}, func() error {
		calls++
		return status.Error(codes.Unavailable, "down")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("unexpected call count %d", calls)
	}
}

func TestIsRetryable(t *testing.T) {
	retryable := []codes.Code{codes.Unavailable, codes.ResourceExhausted, codes.Aborted, codes.Internal}
	for _, code := range retryable {
		if !isRetryable(status.Error(code, "retry")) {
			t.Fatalf("expected %v to be retryable", code)
		}
	}
	permanent := []codes.Code{codes.InvalidArgument, codes.NotFound, codes.PermissionDenied, codes.AlreadyExists}
	for _, code := range permanent {
		if isRetryable(status.Error(code, "permanent")) {
			t.Fatalf("expected %v not to be retryable", code)
		}
	}
	if isRetryable(errors.New("plain")) {
		t.Fatal("expected plain errors not to be retryable")
	}
}

func TestNextDelay(t *testing.T) {
	cfg := Config{Multiplier: 2, MaxDelay: 5 * time.Second}
	if got := nextDelay(100*time.Millisecond, cfg); got != 200*time.Millisecond {
		t.Fatalf("unexpected delay %v", got)
	}
	if got := nextDelay(3*time.Second, cfg); got != 5*time.Second {
		t.Fatalf("expected delay to be capped, got %v", got)
	}

	jittered := Config{Multiplier: 2, MaxDelay: time.Minute, Jitter: true}
	base := 100 * time.Millisecond
	for i := 0; i < 20; i++ {
		got := nextDelay(base, jittered)
		if got < base*2 || got > base*3 {
			t.Fatalf("jittered delay %v outside expected bounds", got)
		}
	}
}
