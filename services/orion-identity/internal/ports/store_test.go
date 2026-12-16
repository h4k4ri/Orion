package ports

import (
	"errors"
	"testing"
)

func TestRecordNotFoundSentinelsAreDistinct(t *testing.T) {
	if ErrUserRecordNotFound == nil || ErrProjectRecordNotFound == nil {
		t.Fatal("not-found sentinels must be defined")
	}
	if errors.Is(ErrUserRecordNotFound, ErrProjectRecordNotFound) {
		t.Fatal("user and project not-found sentinels must be distinct")
	}
	if got := ErrUserRecordNotFound.Error(); got != "user not found in store" {
		t.Fatalf("user sentinel message = %q", got)
	}
	if got := ErrProjectRecordNotFound.Error(); got != "project not found in store" {
		t.Fatalf("project sentinel message = %q", got)
	}
}
