package catalog

import (
	"context"
	"testing"
)

func TestStaticListAdvertisesEveryService(t *testing.T) {
	entries := NewStatic().List(context.Background())

	want := []string{"identity", "api", "placement", "compute", "image", "network", "volume"}
	if len(entries) != len(want) {
		t.Fatalf("entries = %d, want %d", len(entries), len(want))
	}
	for i, name := range want {
		if entries[i].Name != name {
			t.Fatalf("entries[%d].Name = %q, want %q", i, entries[i].Name, name)
		}
		if entries[i].Type != name {
			t.Fatalf("entries[%d].Type = %q, want %q", i, entries[i].Type, name)
		}
		if entries[i].PublicURL == "" {
			t.Fatalf("entries[%d].PublicURL is empty", i)
		}
	}
}

func TestStaticListUsesEnvironmentOverrides(t *testing.T) {
	t.Setenv("ORION_IDENTITY_PUBLIC_URL", "https://identity.example.test")
	t.Setenv("ORION_IMAGE_PUBLIC_URL", "https://image.example.test")

	entries := NewStatic().List(context.Background())
	urls := map[string]string{}
	for _, entry := range entries {
		urls[entry.Name] = entry.PublicURL
	}

	if got := urls["identity"]; got != "https://identity.example.test" {
		t.Fatalf("identity URL = %q", got)
	}
	if got := urls["image"]; got != "https://image.example.test" {
		t.Fatalf("image URL = %q", got)
	}
}
