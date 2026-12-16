package natsx

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

func TestDefaultStreamConfigs(t *testing.T) {
	configs := DefaultStreamConfigs()
	if len(configs) != 3 {
		t.Fatalf("configs = %d, want 3", len(configs))
	}

	byName := make(map[string]StreamConfig, len(configs))
	for _, cfg := range configs {
		byName[cfg.Name] = cfg
	}

	commands, ok := byName[StreamORIONCommands]
	if !ok {
		t.Fatalf("missing %s", StreamORIONCommands)
	}
	for _, subject := range []string{SubjectCommandCompute, SubjectCommandNetwork, SubjectCommandVolume, SubjectCommandImage, SubjectCommandPlacement} {
		if !contains(commands.Subjects, subject) {
			t.Errorf("%s does not cover %s", StreamORIONCommands, subject)
		}
	}

	events, ok := byName[StreamORIONEvents]
	if !ok {
		t.Fatalf("missing %s", StreamORIONEvents)
	}
	for _, subject := range []string{SubjectEventCompute, SubjectEventNetwork, SubjectEventVolume, SubjectEventImage, SubjectEventPlacement} {
		if !contains(events.Subjects, subject) {
			t.Errorf("%s does not cover %s", StreamORIONEvents, subject)
		}
	}

	desired, ok := byName[StreamORIONDesired]
	if !ok {
		t.Fatalf("missing %s", StreamORIONDesired)
	}
	if !contains(desired.Subjects, "orion.desired.compute.>") || !contains(desired.Subjects, "orion.desired.volume.>") {
		t.Errorf("%s subjects = %v", StreamORIONDesired, desired.Subjects)
	}

	for _, cfg := range configs {
		if cfg.MaxAge <= 0 {
			t.Errorf("%s MaxAge = %v", cfg.Name, cfg.MaxAge)
		}
		if cfg.Storage != jetstream.FileStorage {
			t.Errorf("%s Storage = %v", cfg.Name, cfg.Storage)
		}
		if cfg.Replicas != 1 {
			t.Errorf("%s Replicas = %d", cfg.Name, cfg.Replicas)
		}
	}
}

func TestEnsureStreamAppliesDefaults(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	ctx := context.Background()

	if err := client.EnsureStream(ctx, StreamConfig{Name: "TEST_DEFAULTS", Subjects: []string{"test.defaults.>"}}); err != nil {
		t.Fatalf("EnsureStream: %v", err)
	}

	stream, err := client.JS().Stream(ctx, "TEST_DEFAULTS")
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatalf("stream info: %v", err)
	}
	cfg := info.Config
	if cfg.MaxAge != 7*24*time.Hour {
		t.Errorf("MaxAge = %v", cfg.MaxAge)
	}
	if cfg.Storage != jetstream.FileStorage {
		t.Errorf("Storage = %v", cfg.Storage)
	}
	if cfg.Replicas != 1 {
		t.Errorf("Replicas = %d", cfg.Replicas)
	}
}

func TestEnsureStreamKeepsExplicitConfig(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	ctx := context.Background()

	err := client.EnsureStream(ctx, StreamConfig{
		Name:     "TEST_EXPLICIT",
		Subjects: []string{"test.explicit.>"},
		MaxAge:   time.Hour,
		MaxBytes: 1 << 20,
		Storage:  jetstream.MemoryStorage,
		Replicas: 1,
	})
	if err != nil {
		t.Fatalf("EnsureStream: %v", err)
	}

	stream, err := client.JS().Stream(ctx, "TEST_EXPLICIT")
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatalf("stream info: %v", err)
	}
	cfg := info.Config
	if cfg.MaxAge != time.Hour {
		t.Errorf("MaxAge = %v", cfg.MaxAge)
	}
	if cfg.MaxBytes != 1<<20 {
		t.Errorf("MaxBytes = %d", cfg.MaxBytes)
	}
	if cfg.Storage != jetstream.MemoryStorage {
		t.Errorf("Storage = %v", cfg.Storage)
	}
}

func TestEnsureStreamRejectsInvalidConfig(t *testing.T) {
	client := newTestClient(t, startNATS(t))

	err := client.EnsureStream(context.Background(), StreamConfig{Subjects: []string{"test.invalid.>"}})
	if err == nil {
		t.Fatal("expected error for empty stream name")
	}
	if !strings.Contains(err.Error(), "stream create/update") {
		t.Fatalf("error = %v", err)
	}
}

func TestEnsureDefaultStreamsReportsConflicts(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	ctx := context.Background()

	if err := client.EnsureStream(ctx, StreamConfig{Name: "CONFLICT", Subjects: []string{SubjectEventCompute}}); err != nil {
		t.Fatalf("EnsureStream conflict: %v", err)
	}
	if err := client.EnsureDefaultStreams(ctx); err == nil {
		t.Fatal("expected error when default stream subjects conflict")
	}
}

func TestEnsureDefaultStreams(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	ctx := context.Background()

	for attempt := range 2 {
		if err := client.EnsureDefaultStreams(ctx); err != nil {
			t.Fatalf("EnsureDefaultStreams attempt %d: %v", attempt, err)
		}
	}

	for _, name := range []string{StreamORIONCommands, StreamORIONEvents, StreamORIONDesired} {
		if _, err := client.JS().Stream(ctx, name); err != nil {
			t.Errorf("stream %s missing: %v", name, err)
		}
	}
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
