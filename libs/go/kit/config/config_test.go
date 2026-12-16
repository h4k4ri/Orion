package config

import (
	"testing"
	"time"
)

func TestString(t *testing.T) {
	t.Setenv("ORION_TEST_STRING", "configured")
	if got := String("ORION_TEST_STRING", "fallback"); got != "configured" {
		t.Fatalf("String = %q, want %q", got, "configured")
	}

	t.Setenv("ORION_TEST_STRING_EMPTY", "")
	if got := String("ORION_TEST_STRING_EMPTY", "fallback"); got != "" {
		t.Fatalf("String with empty value = %q, want empty", got)
	}

	if got := String("ORION_TEST_STRING_MISSING", "fallback"); got != "fallback" {
		t.Fatalf("String fallback = %q", got)
	}
}

func TestInt(t *testing.T) {
	t.Setenv("ORION_TEST_INT", "42")
	if got := Int("ORION_TEST_INT", 7); got != 42 {
		t.Fatalf("Int = %d, want 42", got)
	}

	t.Setenv("ORION_TEST_INT_INVALID", "not-a-number")
	if got := Int("ORION_TEST_INT_INVALID", 7); got != 7 {
		t.Fatalf("Int invalid = %d, want fallback 7", got)
	}

	t.Setenv("ORION_TEST_INT_EMPTY", "")
	if got := Int("ORION_TEST_INT_EMPTY", 7); got != 7 {
		t.Fatalf("Int empty = %d, want fallback 7", got)
	}

	if got := Int("ORION_TEST_INT_MISSING", 9); got != 9 {
		t.Fatalf("Int fallback = %d, want 9", got)
	}
}

func TestDuration(t *testing.T) {
	t.Setenv("ORION_TEST_DURATION", "250ms")
	if got := Duration("ORION_TEST_DURATION", time.Second); got != 250*time.Millisecond {
		t.Fatalf("Duration = %v, want 250ms", got)
	}

	t.Setenv("ORION_TEST_DURATION_INVALID", "soon")
	if got := Duration("ORION_TEST_DURATION_INVALID", time.Second); got != time.Second {
		t.Fatalf("Duration invalid = %v, want fallback", got)
	}

	if got := Duration("ORION_TEST_DURATION_MISSING", 2*time.Second); got != 2*time.Second {
		t.Fatalf("Duration fallback = %v, want 2s", got)
	}
}

func TestPositiveDuration(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		fallback time.Duration
		expect   time.Duration
	}{
		{name: "positive", value: "3s", fallback: time.Minute, expect: 3 * time.Second},
		{name: "zero", value: "0s", fallback: time.Minute, expect: time.Minute},
		{name: "negative", value: "-5s", fallback: time.Minute, expect: time.Minute},
		{name: "invalid", value: "later", fallback: time.Minute, expect: time.Minute},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ORION_TEST_POSITIVE_DURATION", tc.value)
			if got := PositiveDuration("ORION_TEST_POSITIVE_DURATION", tc.fallback); got != tc.expect {
				t.Fatalf("PositiveDuration = %v, want %v", got, tc.expect)
			}
		})
	}
}
