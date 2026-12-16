package security

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestInMemoryConfirmationStoreStoreValidation(t *testing.T) {
	store := NewInMemoryConfirmationStore()
	ctx := context.Background()

	if err := store.Store(ctx, nil); err == nil {
		t.Fatal("expected error for nil token")
	}
	if err := store.Store(ctx, &ConfirmationToken{ExpiresAt: time.Now().Add(time.Minute)}); err == nil {
		t.Fatal("expected error for empty token value")
	}
	if err := store.Store(ctx, &ConfirmationToken{Token: "t1"}); err == nil {
		t.Fatal("expected error for zero expiry")
	}
	if err := store.Store(ctx, &ConfirmationToken{Token: "t1", ExpiresAt: time.Now().Add(-time.Minute)}); err == nil {
		t.Fatal("expected error for past expiry")
	}

	token := &ConfirmationToken{Token: "t1", ExpiresAt: time.Now().Add(time.Minute)}
	if err := store.Store(ctx, token); err != nil {
		t.Fatalf("store: %v", err)
	}
	if err := store.Store(ctx, token); err == nil {
		t.Fatal("expected error for duplicate token")
	}
}

func TestInMemoryConfirmationStoreGet(t *testing.T) {
	store := NewInMemoryConfirmationStore()
	ctx := context.Background()

	if _, err := store.Get(ctx, "missing"); err == nil {
		t.Fatal("expected error for missing token")
	}

	token := &ConfirmationToken{Token: "t1", ExpiresAt: time.Now().Add(time.Minute)}
	if err := store.Store(ctx, token); err != nil {
		t.Fatalf("store: %v", err)
	}
	stored := store.tokens["t1"]
	stored.ExpiresAt = time.Now().Add(-time.Second)
	if _, err := store.Get(ctx, "t1"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired error, got %v", err)
	}

	used := &ConfirmationToken{Token: "t2", ExpiresAt: time.Now().Add(time.Minute), Used: true}
	store.tokens["t2"] = used
	if _, err := store.Get(ctx, "t2"); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("expected used error, got %v", err)
	}

	fresh := &ConfirmationToken{Token: "t3", ExpiresAt: time.Now().Add(time.Minute)}
	if err := store.Store(ctx, fresh); err != nil {
		t.Fatalf("store: %v", err)
	}
	fresh.Token = "mutated"
	got, err := store.Get(ctx, "t3")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Token != "t3" {
		t.Fatalf("store must keep an isolated copy, got %q", got.Token)
	}
}

func TestInMemoryConfirmationStoreMarkUsed(t *testing.T) {
	store := NewInMemoryConfirmationStore()
	ctx := context.Background()

	if err := store.MarkUsed(ctx, "missing"); err == nil {
		t.Fatal("expected error for missing token")
	}

	token := &ConfirmationToken{Token: "t1", ExpiresAt: time.Now().Add(time.Minute)}
	if err := store.Store(ctx, token); err != nil {
		t.Fatalf("store: %v", err)
	}
	if err := store.MarkUsed(ctx, "t1"); err != nil {
		t.Fatalf("mark used: %v", err)
	}
	if err := store.MarkUsed(ctx, "t1"); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("expected already used error, got %v", err)
	}

	expired := &ConfirmationToken{Token: "t2", ExpiresAt: time.Now().Add(-time.Minute)}
	store.tokens["t2"] = expired
	if err := store.MarkUsed(ctx, "t2"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired error, got %v", err)
	}
}

func TestGenerateSecureToken(t *testing.T) {
	token, err := GenerateSecureToken(24)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	decoded, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("token is not base64url: %v", err)
	}
	if len(decoded) != 24 {
		t.Fatalf("expected 24 random bytes, got %d", len(decoded))
	}
}

func TestGenerateConfirmationCode(t *testing.T) {
	cases := []struct {
		requested int
		wantLen   int
	}{
		{requested: 3, wantLen: 8},
		{requested: 11, wantLen: 8},
		{requested: 6, wantLen: 6},
		{requested: 10, wantLen: 10},
	}
	for _, tc := range cases {
		code, err := GenerateConfirmationCode(tc.requested)
		if err != nil {
			t.Fatalf("generate code: %v", err)
		}
		if len(code) != tc.wantLen {
			t.Fatalf("requested %d: expected %d digits, got %q", tc.requested, tc.wantLen, code)
		}
		for _, r := range code {
			if r < '0' || r > '9' {
				t.Fatalf("code %q contains non-digit %q", code, r)
			}
		}
	}
	if pow10(3) != 1000 || pow10(0) != 1 {
		t.Fatalf("unexpected pow10 results: %d %d", pow10(3), pow10(0))
	}
}

func TestConstantTimeCompare(t *testing.T) {
	if !ConstantTimeCompare("token", "token") {
		t.Fatal("expected equal strings to match")
	}
	if ConstantTimeCompare("token", "other") {
		t.Fatal("expected different strings not to match")
	}
	if ConstantTimeCompare("token", "tokens") {
		t.Fatal("expected different lengths not to match")
	}
	if !ConstantTimeCompareByte([]byte{1, 2, 3}, []byte{1, 2, 3}) {
		t.Fatal("expected equal bytes to match")
	}
	if ConstantTimeCompareByte([]byte{1, 2, 3}, []byte{1, 2, 4}) {
		t.Fatal("expected different bytes not to match")
	}
}

func TestIDGeneratorAndRequestID(t *testing.T) {
	gen := NewIDGenerator("op")
	first := gen.Next()
	if !strings.HasPrefix(first, "op-") {
		t.Fatalf("unexpected id %q", first)
	}
	if len(first) != len("op-")+8 {
		t.Fatalf("unexpected id length %d", len(first))
	}

	requestID := RequestIDGenerator{}.NewRequestID()
	if !strings.HasPrefix(requestID, "req-") || len(requestID) != len("req-")+32 {
		t.Fatalf("unexpected request id %q", requestID)
	}
}

func TestCorrelationID(t *testing.T) {
	if got := GetCorrelationID(context.Background()); got != "" {
		t.Fatalf("expected empty correlation id, got %q", got)
	}
	ctx := NewCorrelationID(context.Background())
	got := GetCorrelationID(ctx)
	if !strings.HasPrefix(got, "corr-") || len(got) != len("corr-")+32 {
		t.Fatalf("unexpected correlation id %q", got)
	}
	if other := NewCorrelationID(context.Background()); other == nil || GetCorrelationID(other) == got {
		t.Fatal("expected a fresh correlation id per context")
	}
}
