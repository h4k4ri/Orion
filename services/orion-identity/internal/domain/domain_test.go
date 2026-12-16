package domain

import (
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/authn"
)

func TestTokenRecordExpired(t *testing.T) {
	expires := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	record := TokenRecord{Token: authn.Token{Value: "tok", ExpiresAt: expires}}

	if record.Expired(expires) {
		t.Fatal("token must not be expired at its expiry instant")
	}
	if !record.Expired(expires.Add(time.Nanosecond)) {
		t.Fatal("token must be expired after its expiry instant")
	}
	if record.Expired(expires.Add(-time.Hour)) {
		t.Fatal("token must not be expired before its expiry instant")
	}
}
