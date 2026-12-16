package health

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type checkFunc func(context.Context) error

func (f checkFunc) Check(ctx context.Context) error { return f(ctx) }

func TestStatusString(t *testing.T) {
	cases := map[Status]string{
		StatusUnknown:   "unknown",
		StatusHealthy:   "healthy",
		StatusUnhealthy: "unhealthy",
		StatusDegraded:  "degraded",
		Status(99):      "unknown",
	}
	for status, want := range cases {
		if got := status.String(); got != want {
			t.Fatalf("status %d: expected %q, got %q", status, want, got)
		}
	}
}

func TestServerWithoutChecks(t *testing.T) {
	server := NewServer()
	if server.Status() != StatusUnknown {
		t.Fatalf("unexpected initial status %v", server.Status())
	}
	status, details, err := server.Check(context.Background())
	if err == nil || status != StatusUnknown || details != nil {
		t.Fatalf("unexpected result status=%v details=%v err=%v", status, details, err)
	}
}

func TestServerHealthyAndUnhealthy(t *testing.T) {
	server := NewServer()
	server.Register("storage", checkFunc(func(context.Context) error { return nil }), 0)
	status, details, err := server.Check(context.Background())
	if err != nil || status != StatusHealthy {
		t.Fatalf("unexpected healthy result status=%v err=%v", status, err)
	}
	if details["storage"] != "healthy" {
		t.Fatalf("unexpected details %#v", details)
	}
	if server.Status() != StatusHealthy {
		t.Fatalf("expected healthy status, got %v", server.Status())
	}

	failing := NewServer()
	failing.Register("database", checkFunc(func(context.Context) error { return errors.New("connection refused") }), 0)
	status, details, err = failing.Check(context.Background())
	if err == nil || status != StatusUnhealthy {
		t.Fatalf("unexpected unhealthy result status=%v err=%v", status, err)
	}
	if !strings.Contains(details["database"], "connection refused") {
		t.Fatalf("unexpected details %#v", details)
	}

	snapshot := failing.Details()
	snapshot["database"] = "mutated"
	if failing.Details()["database"] == "mutated" {
		t.Fatal("Details must return an isolated copy")
	}
}

func TestServerCheckTimeout(t *testing.T) {
	server := NewServer()
	server.Register("slow", checkFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}), time.Millisecond)

	status, details, err := server.Check(context.Background())
	if err == nil || status != StatusUnhealthy {
		t.Fatalf("unexpected result status=%v err=%v", status, err)
	}
	if !strings.Contains(details["slow"], "deadline exceeded") {
		t.Fatalf("expected deadline error, got %q", details["slow"])
	}
}

func TestGRPCServerRegisterUsesDefaultTimeout(t *testing.T) {
	server := NewGRPCServer()
	var deadline time.Duration
	server.Register("memory", checkFunc(func(ctx context.Context) error {
		if d, ok := ctx.Deadline(); ok {
			deadline = time.Until(d)
		}
		return nil
	}))
	status, _, err := server.Check(context.Background())
	if err != nil || status != StatusHealthy {
		t.Fatalf("unexpected result status=%v err=%v", status, err)
	}
	if deadline < 4*time.Second || deadline > 6*time.Second {
		t.Fatalf("unexpected default timeout %v", deadline)
	}
}

func TestMemoryChecker(t *testing.T) {
	if err := MemoryChecker(StatusHealthy).Check(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
