package nats

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/nats-io/nats.go/jetstream"
)

type fakeJetStream struct {
	jetstream.JetStream
	publishErr error
	calls      int
	subject    string
	payload    []byte
}

func (f *fakeJetStream) Publish(_ context.Context, subject string, payload []byte, _ ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	f.calls++
	f.subject = subject
	f.payload = append([]byte(nil), payload...)
	if f.publishErr != nil {
		return nil, f.publishErr
	}
	return &jetstream.PubAck{Stream: "ORION"}, nil
}

func TestPublishInstanceCreate(t *testing.T) {
	t.Parallel()

	js := &fakeJetStream{}
	publisher := &CommandPublisher{js: js}

	err := publisher.PublishInstanceCreate(context.Background(), "msg-1", "op-1", "req-1", BuildInstancePayload{
		InstanceID: "srv-1",
		HostID:     "host-1",
		Name:       "srv",
		VCPUs:      2,
		MemoryMB:   1024,
		DiskGB:     10,
		Image:      &ImagePayload{ID: "img-1"},
		Ports:      []PortPayload{{ID: "port-1"}},
	})
	if err != nil {
		t.Fatalf("PublishInstanceCreate returned error: %v", err)
	}
	if js.calls != 1 || js.subject != "orion.command.compute.instance.create.v1" {
		t.Fatalf("unexpected publish: calls=%d subject=%s", js.calls, js.subject)
	}

	var cmd ComputeCommand
	if err := json.Unmarshal(js.payload, &cmd); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	if cmd.MessageID != "msg-1" || cmd.OperationID != "op-1" || cmd.RequestID != "req-1" || cmd.Action != "build_instance" {
		t.Fatalf("unexpected command: %#v", cmd)
	}
	var payload BuildInstancePayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.InstanceID != "srv-1" || payload.Image == nil || payload.Image.ID != "img-1" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
}

func TestPublishInstanceCreateReportsPublishFailure(t *testing.T) {
	t.Parallel()

	publisher := &CommandPublisher{js: &fakeJetStream{publishErr: errors.New("nats down")}}
	err := publisher.PublishInstanceCreate(context.Background(), "msg-1", "op-1", "req-1", BuildInstancePayload{})
	if err == nil {
		t.Fatal("expected publish error")
	}
}

func TestPublishInstanceDestroy(t *testing.T) {
	t.Parallel()

	js := &fakeJetStream{}
	publisher := &CommandPublisher{js: js}

	if err := publisher.PublishInstanceDestroy(context.Background(), "msg-1", "op-1", DestroyInstancePayload{InstanceID: "srv-1"}); err != nil {
		t.Fatalf("PublishInstanceDestroy returned error: %v", err)
	}
	if js.subject != "orion.command.compute.instance.destroy.v1" {
		t.Fatalf("unexpected subject: %s", js.subject)
	}

	var cmd ComputeCommand
	if err := json.Unmarshal(js.payload, &cmd); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	if cmd.Action != "destroy_instance" {
		t.Fatalf("unexpected action: %s", cmd.Action)
	}
}

func TestPublishInstanceDestroyReportsPublishFailure(t *testing.T) {
	t.Parallel()

	publisher := &CommandPublisher{js: &fakeJetStream{publishErr: errors.New("nats down")}}
	if err := publisher.PublishInstanceDestroy(context.Background(), "msg-1", "op-1", DestroyInstancePayload{}); err == nil {
		t.Fatal("expected publish error")
	}
}

func TestPublishDesiredState(t *testing.T) {
	t.Parallel()

	js := &fakeJetStream{}
	publisher := &CommandPublisher{js: js}

	instance := &DesiredInstance{InstanceID: "srv-1", DesiredState: "Running", Generation: 42}
	if err := publisher.PublishDesiredState(context.Background(), "host-1", 42, instance, "srv-2"); err != nil {
		t.Fatalf("PublishDesiredState returned error: %v", err)
	}
	if js.subject != "orion.desired.compute.host-1.v1" {
		t.Fatalf("unexpected subject: %s", js.subject)
	}

	var update DesiredStateUpdate
	if err := json.Unmarshal(js.payload, &update); err != nil {
		t.Fatalf("unmarshal update: %v", err)
	}
	if update.HostID != "host-1" || update.Generation != 42 {
		t.Fatalf("unexpected update: %#v", update)
	}
	if update.Instances["srv-1"].DesiredState != "Running" {
		t.Fatalf("missing desired instance: %#v", update.Instances)
	}
	if len(update.DeletedInstances) != 1 || update.DeletedInstances[0] != "srv-2" {
		t.Fatalf("unexpected deleted instances: %#v", update.DeletedInstances)
	}
}

func TestPublishDesiredStateWithoutInstanceOrDeleted(t *testing.T) {
	t.Parallel()

	js := &fakeJetStream{}
	publisher := &CommandPublisher{js: js}

	if err := publisher.PublishDesiredState(context.Background(), "host-1", 1, nil, ""); err != nil {
		t.Fatalf("PublishDesiredState returned error: %v", err)
	}

	var update DesiredStateUpdate
	if err := json.Unmarshal(js.payload, &update); err != nil {
		t.Fatalf("unmarshal update: %v", err)
	}
	if update.Instances != nil || update.DeletedInstances != nil {
		t.Fatalf("unexpected update: %#v", update)
	}
}

func TestPublishDesiredStateReportsPublishFailure(t *testing.T) {
	t.Parallel()

	publisher := &CommandPublisher{js: &fakeJetStream{publishErr: errors.New("nats down")}}
	if err := publisher.PublishDesiredState(context.Background(), "host-1", 1, nil, ""); err == nil {
		t.Fatal("expected publish error")
	}
}

func TestPublishInstanceAttachVolume(t *testing.T) {
	t.Parallel()

	js := &fakeJetStream{}
	publisher := &CommandPublisher{js: js}

	if err := publisher.PublishInstanceAttachVolume(context.Background(), "msg-1", "op-1", map[string]any{"volume_id": "vol-1"}); err != nil {
		t.Fatalf("PublishInstanceAttachVolume returned error: %v", err)
	}
	if js.subject != "orion.command.compute.instance.attach_volume.v1" {
		t.Fatalf("unexpected subject: %s", js.subject)
	}

	var cmd ComputeCommand
	if err := json.Unmarshal(js.payload, &cmd); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	if cmd.Action != "attach_volume" {
		t.Fatalf("unexpected action: %s", cmd.Action)
	}
}

func TestPublishInstanceAttachVolumeReportsPublishFailure(t *testing.T) {
	t.Parallel()

	publisher := &CommandPublisher{js: &fakeJetStream{publishErr: errors.New("nats down")}}
	if err := publisher.PublishInstanceAttachVolume(context.Background(), "msg-1", "op-1", map[string]any{}); err == nil {
		t.Fatal("expected publish error")
	}
}

func TestPublishInstanceDetachVolume(t *testing.T) {
	t.Parallel()

	js := &fakeJetStream{}
	publisher := &CommandPublisher{js: js}

	if err := publisher.PublishInstanceDetachVolume(context.Background(), "msg-1", "op-1", map[string]any{"volume_id": "vol-1"}); err != nil {
		t.Fatalf("PublishInstanceDetachVolume returned error: %v", err)
	}
	if js.subject != "orion.command.compute.instance.detach_volume.v1" {
		t.Fatalf("unexpected subject: %s", js.subject)
	}

	var cmd ComputeCommand
	if err := json.Unmarshal(js.payload, &cmd); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	if cmd.Action != "detach_volume" {
		t.Fatalf("unexpected action: %s", cmd.Action)
	}
}

func TestPublishInstanceDetachVolumeReportsPublishFailure(t *testing.T) {
	t.Parallel()

	publisher := &CommandPublisher{js: &fakeJetStream{publishErr: errors.New("nats down")}}
	if err := publisher.PublishInstanceDetachVolume(context.Background(), "msg-1", "op-1", map[string]any{}); err == nil {
		t.Fatal("expected publish error")
	}
}

func TestMustMarshalHandlesUnsupportedValues(t *testing.T) {
	t.Parallel()

	if data := mustMarshal(map[string]any{"bad": func() {}}); data != nil {
		t.Fatalf("expected nil payload, got %q", data)
	}
	if data := mustMarshal(map[string]string{"ok": "value"}); string(data) != `{"ok":"value"}` {
		t.Fatalf("unexpected payload: %s", data)
	}
}
