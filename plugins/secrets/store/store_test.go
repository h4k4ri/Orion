package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMemorySecretLifecycleRoundtrip(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// First create inserts with version v1 and the caller-provided id.
	result, err := memory.Create(ctx, CreateSecret{
		ID: "secret-1f2e3d4c", ProjectID: "proj-1", Name: "db-password",
		Value: "first-value", Type: "opaque", Now: at,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if result.Rotated || result.PreviousVersion != "" {
		t.Fatalf("first Create = %+v, want fresh insert", result)
	}
	if result.Secret.Version != "v1" || result.Secret.ID != "secret-1f2e3d4c" {
		t.Fatalf("stored = %+v, want id secret-1f2e3d4c version v1", result.Secret)
	}

	got, err := memory.Get(ctx, "proj-1", "db-password")
	if err != nil || got.Value != "first-value" || got.Version != "v1" {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if _, err := memory.Get(ctx, "proj-1", "missing"); err != ErrNotFound {
		t.Fatalf("Get(missing) = %v, want ErrNotFound", err)
	}

	// Upserting the same (projectId, name) rotates: value replaced, version
	// incremented, previous version reported and the identity key kept.
	rotated, err := memory.Create(ctx, CreateSecret{
		ID: "secret-aaaaaaaa", ProjectID: "proj-1", Name: "db-password",
		Value: "second-value", Type: "", Now: at.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Create(rotation): %v", err)
	}
	if !rotated.Rotated || rotated.PreviousVersion != "v1" {
		t.Fatalf("rotation = %+v, want rotated with previous v1", rotated)
	}
	if rotated.Secret.Version != "v2" || rotated.Secret.ID != "secret-1f2e3d4c" {
		t.Fatalf("rotated = %+v, want original id with version v2", rotated)
	}
	if rotated.Secret.Value != "second-value" || rotated.Secret.Type != "opaque" {
		t.Fatalf("rotated secret = %+v, want new value keeping the type", rotated)
	}

	if err := memory.RecordRotation(ctx, Rotation{
		ProjectID: "proj-1", Name: "db-password", Version: "v2",
		PreviousVersion: "v1", At: at.Add(time.Minute),
	}); err != nil {
		t.Fatalf("RecordRotation: %v", err)
	}
	rotations := memory.Rotations()
	if len(rotations) != 1 || rotations[0].Version != "v2" || rotations[0].PreviousVersion != "v1" {
		t.Fatalf("Rotations = %+v, want one v1 -> v2 rotation", rotations)
	}

	listed, err := memory.List(ctx, "proj-1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("List = %+v, %v", listed, err)
	}
	if other, err := memory.List(ctx, "proj-other"); err != nil || len(other) != 0 {
		t.Fatalf("List(other project) = %+v, %v", other, err)
	}

	// Delete removes the secret and is idempotent.
	if err := memory.Delete(ctx, "proj-1", "db-password"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := memory.Delete(ctx, "proj-1", "db-password"); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
	if _, err := memory.Get(ctx, "proj-1", "db-password"); err != ErrNotFound {
		t.Fatalf("Get after delete = %v, want ErrNotFound", err)
	}
}

func TestMemoryCreateRejectsMissingKey(t *testing.T) {
	memory := NewMemory()
	if _, err := memory.Create(context.Background(), CreateSecret{Name: "n", Value: "v"}); err == nil {
		t.Fatal("Create without projectId must fail")
	}
	if _, err := memory.Create(context.Background(), CreateSecret{ProjectID: "p", Value: "v"}); err == nil {
		t.Fatal("Create without name must fail")
	}
}

// TestMemoryConcurrentUpserts runs parallel writers against one secret and
// asserts the versions stay consecutive, which is only possible when the
// upsert is serialized. Run under -race by the package test suite.
func TestMemoryConcurrentUpserts(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()
	const writers = 16

	var wg sync.WaitGroup
	results := make([]CreateResult, writers)
	errs := make([]error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			result, err := memory.Create(ctx, CreateSecret{
				ID: fmt.Sprintf("secret-%08x", index), ProjectID: "proj-1", Name: "token",
				Value: fmt.Sprintf("value-%d", index), Now: time.Now(),
			})
			results[index], errs[index] = result, err
			if err == nil && result.Rotated {
				if recordErr := memory.RecordRotation(ctx, Rotation{
					ProjectID: "proj-1", Name: "token", Version: result.Secret.Version,
					PreviousVersion: result.PreviousVersion, At: time.Now(),
				}); recordErr != nil {
					errs[index] = recordErr
				}
			}
		}(i)
	}
	wg.Wait()

	inserts, rotations := 0, 0
	for i := 0; i < writers; i++ {
		if errs[i] != nil {
			t.Fatalf("writer %d: %v", i, errs[i])
		}
		if results[i].Rotated {
			rotations++
		} else {
			inserts++
		}
	}
	if inserts != 1 || rotations != writers-1 {
		t.Fatalf("inserts = %d, rotations = %d, want 1 and %d", inserts, rotations, writers-1)
	}

	final, err := memory.Get(ctx, "proj-1", "token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if want := fmt.Sprintf("v%d", writers); final.Version != want {
		t.Fatalf("final version = %s, want %s", final.Version, want)
	}
	if got := len(memory.Rotations()); got != writers-1 {
		t.Fatalf("recorded rotations = %d, want %d", got, writers-1)
	}
	if !strings.HasPrefix(final.ID, "secret-") {
		t.Fatalf("final id = %q, want secret- prefix", final.ID)
	}
}

// TestMemoryConcurrentDistinctKeys checks parallel writers on different
// secrets do not interfere with each other.
func TestMemoryConcurrentDistinctKeys(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()
	const writers = 8

	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := memory.Create(ctx, CreateSecret{
				ID: fmt.Sprintf("secret-%08x", index), ProjectID: "proj-1",
				Name: fmt.Sprintf("name-%d", index), Value: "v", Now: time.Now(),
			})
			errs[index] = err
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	listed, err := memory.List(ctx, "proj-1")
	if err != nil || len(listed) != writers {
		t.Fatalf("List = %d secrets, %v, want %d", len(listed), err, writers)
	}
	for _, secret := range listed {
		if secret.Version != "v1" {
			t.Fatalf("%s version = %s, want v1", secret.Name, secret.Version)
		}
	}
}

func TestNextVersion(t *testing.T) {
	cases := map[string]string{
		"v1": "v2", "v2": "v3", "v9": "v10", "": "v2", "garbage": "v2",
	}
	for current, want := range cases {
		if got := NextVersion(current); got != want {
			t.Errorf("NextVersion(%q) = %q, want %q", current, got, want)
		}
	}
}

// TestPostgresRequiresDSN keeps the optional store honest: without a DSN it
// fails fast instead of silently falling back to memory.
func TestPostgresRequiresDSN(t *testing.T) {
	if _, err := NewPostgres(context.Background(), ""); err == nil {
		t.Fatal("NewPostgres with empty dsn must fail")
	}
}
