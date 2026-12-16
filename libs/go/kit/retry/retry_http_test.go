package retry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDefaultPolicy(t *testing.T) {
	policy := DefaultPolicy()
	if policy.MaxAttempts != 5 || policy.Initial != time.Second || policy.MaxDelay != 30*time.Second {
		t.Fatalf("unexpected default policy: %#v", policy)
	}
}

func TestDoSucceedsWithoutRetry(t *testing.T) {
	attempts := 0
	err := Do(context.Background(), DefaultPolicy(), func(context.Context) error {
		attempts++
		return nil
	}, func(error) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("expected a single attempt, got %d", attempts)
	}
}

func TestDoStopsOnNonRetryableError(t *testing.T) {
	sentinel := errors.New("permanent")
	attempts := 0
	err := Do(context.Background(), Policy{MaxAttempts: 5, Initial: time.Millisecond, MaxDelay: time.Millisecond}, func(context.Context) error {
		attempts++
		return sentinel
	}, func(error) bool { return false })
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected a single attempt, got %d", attempts)
	}
}

func TestDoNormalizesZeroPolicy(t *testing.T) {
	attempts := 0
	err := Do(context.Background(), Policy{}, func(context.Context) error {
		attempts++
		return errors.New("temporary")
	}, func(error) bool { return true })
	if err == nil {
		t.Fatal("expected error after bounded attempt")
	}
	if attempts != 1 {
		t.Fatalf("expected a single attempt, got %d", attempts)
	}
}

func TestDoClampsDelayToMaxDelay(t *testing.T) {
	start := time.Now()
	attempts := 0
	err := Do(context.Background(), Policy{MaxAttempts: 3, Initial: time.Hour, MaxDelay: time.Millisecond}, func(context.Context) error {
		attempts++
		return errors.New("temporary")
	}, func(error) bool { return true })
	if err == nil || attempts != 3 {
		t.Fatalf("expected three attempts, got %d (%v)", attempts, err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("max delay was not applied: %s", elapsed)
	}
}

func TestDoReturnsContextErrorWhenCanceledDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	err := Do(ctx, Policy{MaxAttempts: 3, Initial: 50 * time.Millisecond, MaxDelay: time.Second}, func(context.Context) error {
		attempts++
		cancel()
		return errors.New("temporary")
	}, func(error) bool { return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected one attempt before cancellation, got %d", attempts)
	}
}

func TestDoReturnsContextErrorWhenAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Do(ctx, Policy{MaxAttempts: 2, Initial: time.Millisecond, MaxDelay: time.Millisecond}, func(context.Context) error {
		return nil
	}, func(error) bool { return true })
	if err != nil {
		t.Fatalf("operation should run even with a canceled context: %v", err)
	}
	err = Do(ctx, Policy{MaxAttempts: 2, Initial: time.Millisecond, MaxDelay: time.Millisecond}, func(context.Context) error {
		return errors.New("temporary")
	}, func(error) bool { return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func TestMaxInt64(t *testing.T) {
	if got := maxInt64(2, 1); got != 2 {
		t.Fatalf("expected 2, got %d", got)
	}
	if got := maxInt64(1, 2); got != 2 {
		t.Fatalf("expected 2, got %d", got)
	}
}

type flakyRoundTripper struct {
	failures int32
	inner    http.RoundTripper
	calls    atomic.Int32
}

func (f *flakyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	if f.calls.Load() <= f.failures {
		return nil, errors.New("connection reset")
	}
	return f.inner.RoundTrip(req)
}

func TestDoHTTPRetriesTransportFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(body)
	}))
	defer server.Close()
	client := &http.Client{Transport: &flakyRoundTripper{failures: 1, inner: http.DefaultTransport}}
	headers := http.Header{"X-Orion-Test": []string{"retry"}}
	resp, err := DoHTTP(context.Background(), client, http.MethodPost, server.URL, []byte(`{"ok":true}`), headers)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("request body was not rebuilt: %q", body)
	}
}

func TestDoHTTPReturnsLastError(t *testing.T) {
	client := &http.Client{Transport: &flakyRoundTripper{failures: 10, inner: http.DefaultTransport}}
	start := time.Now()
	resp, err := DoHTTP(context.Background(), client, http.MethodGet, "http://127.0.0.1:1/health", nil, http.Header{})
	if err == nil || resp != nil {
		t.Fatalf("expected failure, got resp=%v err=%v", resp, err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("retry budget exceeded: %s", elapsed)
	}
}

func TestDoHTTPDoesNotRetryCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Transport: &flakyRoundTripper{failures: 1, inner: http.DefaultTransport}}
	start := time.Now()
	resp, err := DoHTTP(ctx, client, http.MethodGet, "http://127.0.0.1:1/health", nil, http.Header{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if resp != nil {
		t.Fatalf("expected nil response, got %#v", resp)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("canceled context should not wait for retries: %s", elapsed)
	}
}

func TestDoHTTPRejectsInvalidRequest(t *testing.T) {
	client := &http.Client{Transport: &flakyRoundTripper{failures: 0, inner: http.DefaultTransport}}
	_, err := DoHTTP(context.Background(), client, http.MethodGet, "http://example.com/\x7f", nil, http.Header{})
	if err == nil || !strings.Contains(err.Error(), "invalid control character") {
		t.Fatalf("expected request construction error, got %v", err)
	}
}
