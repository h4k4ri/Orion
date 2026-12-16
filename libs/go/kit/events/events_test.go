package events

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/task"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func startNATSServer(t *testing.T) string {
	t.Helper()

	binary, err := exec.LookPath("nats-server")
	if err != nil {
		t.Skip("nats-server binary not available")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}

	cmd := exec.Command(binary,
		"-a", "127.0.0.1",
		"-p", strconv.Itoa(port),
		"-js",
		"-sd", t.TempDir(),
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start nats-server: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	address := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return "nats://" + address
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("nats-server did not become ready: %s", stderr.String())
	return ""
}

func TestTaskSubject(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		eventType string
		want      string
	}{
		{name: "server created", kind: "server.create", eventType: TaskCreated, want: "orion.event.compute.instance.created.v1"},
		{name: "compute started", kind: "compute.server", eventType: TaskStarted, want: "orion.event.compute.instance.started.v1"},
		{name: "network created", kind: "network.port.create", eventType: TaskCreated, want: "orion.event.network.resource.created.v1"},
		{name: "volume succeeded", kind: "volume.attach", eventType: TaskSucceeded, want: "orion.event.volume.resource.created.v1"},
		{name: "volume failed", kind: "volume.detach", eventType: TaskFailed, want: "orion.event.volume.resource.failed.v1"},
		{name: "empty kind", kind: "", eventType: TaskStarted, want: "orion.event.compute.instance.started.v1"},
		{name: "unknown kind", kind: "image.upload", eventType: "task.custom", want: "orion.event.compute.instance.updated.v1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			subject := taskSubject(TaskEvent{EventType: tc.eventType, Task: task.Task{Kind: tc.kind}})
			if subject != tc.want {
				t.Fatalf("taskSubject = %q, want %q", subject, tc.want)
			}
		})
	}
}

func TestResourceSubject(t *testing.T) {
	cases := []struct {
		name         string
		resourceType string
		eventType    string
		want         string
	}{
		{name: "volume resource", resourceType: "volume", eventType: "volume.created", want: "orion.event.volume.volume.created.v1"},
		{name: "volume domain from event", resourceType: "", eventType: "volume.deleted", want: "orion.event.volume.volume.deleted.v1"},
		{name: "resource from event domain", resourceType: "", eventType: "network.port.created", want: "orion.event.network.network.port.created.v1"},
		{name: "verb without domain", resourceType: "port", eventType: "created", want: "orion.event.network.port.created.v1"},
		{name: "fallback resource", resourceType: "", eventType: "created", want: "orion.event.network.resource.created.v1"},
		{name: "blank event type", resourceType: "server", eventType: "", want: "orion.event.network.server.updated.v1"},
		{name: "all blank", resourceType: "", eventType: "", want: "orion.event.network.resource.updated.v1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			subject := resourceSubject(ResourceEvent{ResourceType: tc.resourceType, EventType: tc.eventType})
			if subject != tc.want {
				t.Fatalf("resourceSubject = %q, want %q", subject, tc.want)
			}
		})
	}
}

func TestNoopPublisher(t *testing.T) {
	publisher := NoopPublisher{}
	if err := publisher.PublishTask(context.Background(), TaskEvent{EventType: TaskCreated}); err != nil {
		t.Fatalf("PublishTask: %v", err)
	}
	if err := publisher.PublishResource(context.Background(), ResourceEvent{EventType: "volume.created"}); err != nil {
		t.Fatalf("PublishResource: %v", err)
	}
}

func TestNewNATSPublisherRejectsInvalidURL(t *testing.T) {
	_, err := NewNATSPublisher("nats://[::1")
	if err == nil {
		t.Fatal("expected error for invalid NATS URL")
	}
	if !strings.Contains(err.Error(), "nats connect") {
		t.Fatalf("error = %v, want nats connect context", err)
	}
}

func TestNewNATSPublisherReportsStreamConflict(t *testing.T) {
	serverURL := startNATSServer(t)

	conn, err := nats.Connect(serverURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatalf("jetstream: %v", err)
	}
	_, err = js.CreateOrUpdateStream(context.Background(), jetstream.StreamConfig{
		Name:     "CONFLICT",
		Subjects: []string{"orion.event.compute.>"},
	})
	if err != nil {
		t.Fatalf("create conflicting stream: %v", err)
	}

	_, err = NewNATSPublisher(serverURL)
	if err == nil {
		t.Fatal("expected error when event streams conflict")
	}
	if !strings.Contains(err.Error(), "ensure event streams") {
		t.Fatalf("error = %v, want ensure event streams context", err)
	}
}

func TestNATSPublisherDeliversEvents(t *testing.T) {
	serverURL := startNATSServer(t)

	publisher, err := NewNATSPublisher(serverURL)
	if err != nil {
		t.Fatalf("NewNATSPublisher: %v", err)
	}
	t.Cleanup(publisher.Close)

	conn, err := nats.Connect(serverURL)
	if err != nil {
		t.Fatalf("connect subscriber: %v", err)
	}
	t.Cleanup(conn.Close)

	sub, err := conn.SubscribeSync("orion.event.>")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := conn.Flush(); err != nil {
		t.Fatalf("flush subscription: %v", err)
	}

	ctx := context.Background()
	taskEvent := TaskEvent{
		EventType:     TaskCreated,
		OperationID:   "op-1",
		ObservedState: "pending",
		Task:          task.Task{ID: "task-1", Kind: "server.create", Scope: "project-1", TargetRef: "server-1"},
	}
	if err := publisher.PublishTask(ctx, taskEvent); err != nil {
		t.Fatalf("PublishTask: %v", err)
	}

	message, err := sub.NextMsg(5 * time.Second)
	if err != nil {
		t.Fatalf("receive task event: %v", err)
	}
	if message.Subject != "orion.event.compute.instance.created.v1" {
		t.Fatalf("task event subject = %q", message.Subject)
	}
	var published TaskEvent
	if err := json.Unmarshal(message.Data, &published); err != nil {
		t.Fatalf("decode task event: %v", err)
	}
	if published.EventType != TaskCreated || published.OperationID != "op-1" || published.Task.ID != "task-1" {
		t.Fatalf("task event payload = %+v", published)
	}

	resourceEvent := ResourceEvent{
		EventType:    "port.created",
		ResourceType: "port",
		ResourceID:   "port-1",
		ProjectID:    "project-1",
		Status:       "active",
		OccurredAt:   time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
	}
	if err := publisher.PublishResource(ctx, resourceEvent); err != nil {
		t.Fatalf("PublishResource: %v", err)
	}

	message, err = sub.NextMsg(5 * time.Second)
	if err != nil {
		t.Fatalf("receive resource event: %v", err)
	}
	if message.Subject != "orion.event.network.port.created.v1" {
		t.Fatalf("resource event subject = %q", message.Subject)
	}
	var publishedResource ResourceEvent
	if err := json.Unmarshal(message.Data, &publishedResource); err != nil {
		t.Fatalf("decode resource event: %v", err)
	}
	if publishedResource.ResourceID != "port-1" || publishedResource.EventType != "port.created" {
		t.Fatalf("resource event payload = %+v", publishedResource)
	}
}

func TestNATSPublisherReportsCancelledContext(t *testing.T) {
	serverURL := startNATSServer(t)

	publisher, err := NewNATSPublisher(serverURL)
	if err != nil {
		t.Fatalf("NewNATSPublisher: %v", err)
	}
	t.Cleanup(publisher.Close)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := publisher.PublishTask(ctx, TaskEvent{EventType: TaskCreated, Task: task.Task{ID: "task-2", Kind: "server.create"}}); err == nil {
		t.Fatal("expected cancelled publish to fail")
	}
	if err := publisher.PublishResource(ctx, ResourceEvent{EventType: "volume.created", ResourceType: "volume", ResourceID: "volume-1"}); err == nil {
		t.Fatal("expected cancelled resource publish to fail")
	}
}
