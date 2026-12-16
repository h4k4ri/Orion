package ids

import (
	"strings"
	"testing"
	"uuid"
)

func TestNew(t *testing.T) {
	id := New("req")
	prefix, value, ok := strings.Cut(id, "_")
	if !ok || prefix != "req" {
		t.Fatalf("New = %q, want req_<uuid>", id)
	}

	parsed, err := uuid.Parse(value)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", value, err)
	}
	if parsed.String() != value {
		t.Fatalf("uuid roundtrip = %q, want %q", parsed.String(), value)
	}
	if version := parsed[6] >> 4; version != 7 {
		t.Fatalf("uuid version = %d, want 7", version)
	}
}

func TestNewIsUnique(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for range 64 {
		id := New("op")
		if _, err := uuid.Parse(strings.TrimPrefix(id, "op_")); err != nil {
			t.Fatalf("invalid generated id %q: %v", id, err)
		}
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("duplicate id generated: %q", id)
		}
		seen[id] = struct{}{}
	}
}
