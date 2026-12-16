package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/image"
)

type fakeService struct {
	list         []image.Image
	getResult    image.Image
	getErr       error
	createResult image.Image
	createErr    error
	uploadResult image.Image
	uploadErr    error
	deleteErr    error
}

func (f *fakeService) ListImages(context.Context) []image.Image { return f.list }

func (f *fakeService) GetImage(context.Context, string) (image.Image, error) {
	return f.getResult, f.getErr
}

func (f *fakeService) CreateImage(context.Context, image.Image) (image.Image, error) {
	return f.createResult, f.createErr
}

func (f *fakeService) UploadImage(context.Context, string, io.Reader) (image.Image, error) {
	return f.uploadResult, f.uploadErr
}

func (f *fakeService) DeleteImage(context.Context, string) error { return f.deleteErr }

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRunServesAndShutsDown(t *testing.T) {
	t.Setenv("ORION_IMAGE_STORE_DIR", t.TempDir())
	t.Setenv("ORION_IMAGE_LISTEN_ADDR", "127.0.0.1:0")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	service := &fakeService{list: []image.Image{{ID: "img_1"}}}
	factory := func(string) (imageService, error) { return service, nil }

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), factory); err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestRunPropagatesServiceError(t *testing.T) {
	t.Setenv("ORION_IMAGE_STORE_DIR", t.TempDir())
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	want := errors.New("store unavailable")
	factory := func(string) (imageService, error) { return nil, want }

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), factory); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestMainExitShutsDownOnSignal(t *testing.T) {
	t.Setenv("ORION_IMAGE_STORE_DIR", t.TempDir())
	t.Setenv("ORION_IMAGE_LISTEN_ADDR", "127.0.0.1:0")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	started := make(chan struct{})
	factory := func(string) (imageService, error) {
		close(started)
		return &fakeService{}, nil
	}
	done := make(chan struct{})
	go func() {
		mainExit(factory)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("service did not start")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mainExit did not return after SIGTERM")
	}
}
