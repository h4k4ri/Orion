package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/libs/go/kit/image"
)

type fetchRoute struct {
	status  int
	body    string
	err     error
	readErr error
}

type fakeFetcher struct {
	routes map[string]fetchRoute
	calls  []string
}

func newFakeFetcher() *fakeFetcher {
	return &fakeFetcher{routes: map[string]fetchRoute{}}
}

func (f *fakeFetcher) fetch(url string) (*http.Response, error) {
	f.calls = append(f.calls, url)
	route, ok := f.routes[url]
	if !ok {
		return nil, fmt.Errorf("unexpected fetch %s", url)
	}
	if route.err != nil {
		return nil, route.err
	}
	body := io.Reader(strings.NewReader(route.body))
	if route.readErr != nil {
		body = &errorReader{err: route.readErr}
	}
	return &http.Response{
		StatusCode: route.status,
		Body:       io.NopCloser(body),
	}, nil
}

func (f *fakeFetcher) route(url string, route fetchRoute) {
	f.routes[url] = route
}

func (f *fakeFetcher) called(url string) bool {
	for _, call := range f.calls {
		if call == url {
			return true
		}
	}
	return false
}

type errorReader struct {
	err error
}

func (r *errorReader) Read([]byte) (int, error) {
	return 0, r.err
}

func checksumOf(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
}

func cirrosRoutes(content string) (string, string, string, string) {
	imageURL := cirrosBaseURL + cirrosFileName
	checksumURL := cirrosBaseURL + "SHA256SUMS"
	checksum := checksumOf(content)
	return imageURL, checksumURL, checksum, content
}

func TestNewServiceDownloadsAndCachesCirros(t *testing.T) {
	dir := t.TempDir()
	imageURL, checksumURL, checksum, content := cirrosRoutes("cirros disk")
	fetcher := newFakeFetcher()
	fetcher.route(checksumURL, fetchRoute{status: http.StatusOK, body: checksum + "  " + cirrosFileName + "\n"})
	fetcher.route(imageURL, fetchRoute{status: http.StatusOK, body: content})

	service, err := newService(dir, fetcher.fetch)
	if err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(dir, cirrosFileName)
	data, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("content = %q", data)
	}
	img, err := service.GetImage(context.Background(), "img_cirros_0_6_3_x86_64")
	if err != nil {
		t.Fatal(err)
	}
	if img.ChecksumSHA256 != checksum || img.SizeBytes != int64(len(content)) || img.Status != "active" {
		t.Fatalf("image = %#v", img)
	}
	if img.Path != targetPath || img.DiskFormat != "qcow2" || img.Visibility != "public" {
		t.Fatalf("image = %#v", img)
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, want 0644", info.Mode().Perm())
	}

	cached := newFakeFetcher()
	cached.route(checksumURL, fetchRoute{status: http.StatusOK, body: checksum + "  " + cirrosFileName + "\n"})
	if _, err := newService(dir, cached.fetch); err != nil {
		t.Fatal(err)
	}
	if cached.called(imageURL) {
		t.Fatal("cached image must not be downloaded again")
	}
}

func TestNewServiceReplacesCorruptCachedImage(t *testing.T) {
	dir := t.TempDir()
	imageURL, checksumURL, checksum, content := cirrosRoutes("fresh disk")
	if err := os.WriteFile(filepath.Join(dir, cirrosFileName), []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	fetcher := newFakeFetcher()
	fetcher.route(checksumURL, fetchRoute{status: http.StatusOK, body: checksum + "  " + cirrosFileName + "\n"})
	fetcher.route(imageURL, fetchRoute{status: http.StatusOK, body: content})

	if _, err := newService(dir, fetcher.fetch); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, cirrosFileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("content = %q", data)
	}
}

func TestNewServiceFailures(t *testing.T) {
	imageURL, checksumURL, checksum, content := cirrosRoutes("disk")
	validChecksum := fetchRoute{status: http.StatusOK, body: checksum + "  " + cirrosFileName + "\n"}

	tests := []struct {
		name   string
		routes map[string]fetchRoute
		setup  func(t *testing.T, dir string)
	}{
		{
			name:   "checksum network error",
			routes: map[string]fetchRoute{checksumURL: {err: errors.New("network down")}},
		},
		{
			name:   "checksum status",
			routes: map[string]fetchRoute{checksumURL: {status: http.StatusInternalServerError}},
		},
		{
			name:   "checksum missing entry",
			routes: map[string]fetchRoute{checksumURL: {status: http.StatusOK, body: "abc  other.img\n"}},
		},
		{
			name:   "checksum read error",
			routes: map[string]fetchRoute{checksumURL: {status: http.StatusOK, readErr: errors.New("read failed")}},
		},
		{
			name: "download network error",
			routes: map[string]fetchRoute{
				checksumURL: validChecksum,
				imageURL:    {err: errors.New("network down")},
			},
		},
		{
			name: "download status",
			routes: map[string]fetchRoute{
				checksumURL: validChecksum,
				imageURL:    {status: http.StatusNotFound},
			},
		},
		{
			name: "checksum mismatch",
			routes: map[string]fetchRoute{
				checksumURL: validChecksum,
				imageURL:    {status: http.StatusOK, body: content + "tampered"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fetcher := newFakeFetcher()
			for url, route := range tt.routes {
				fetcher.route(url, route)
			}
			if _, err := newService(t.TempDir(), fetcher.fetch); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestNewServiceRejectsUncreatableStoreDir(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(parent, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newService(filepath.Join(parent, "sub"), newFakeFetcher().fetch); err == nil {
		t.Fatal("expected mkdir error")
	}
}

func TestEnsureDownloadedCreateFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing", cirrosFileName)
	if err := ensureDownloaded(missing, "http://image", "checksum", newFakeFetcher().fetch); err == nil {
		t.Fatal("expected create error")
	}
}

func TestSHA256FileMissing(t *testing.T) {
	if _, err := sha256File(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error")
	}
}

func TestListAndGetImages(t *testing.T) {
	dir := t.TempDir()
	service := &Service{storeDir: dir, images: map[string]image.Image{}}
	created, err := service.CreateImage(context.Background(), image.Image{Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != "queued" || created.Visibility != "private" {
		t.Fatalf("created = %#v", created)
	}

	images := service.ListImages(context.Background())
	if len(images) != 1 || images[0].ID != created.ID {
		t.Fatalf("images = %#v", images)
	}
	if _, err := service.GetImage(context.Background(), "img_missing"); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("error = %v, want ErrImageNotFound", err)
	}
}

func TestCreateImageRequiresName(t *testing.T) {
	service := &Service{storeDir: t.TempDir(), images: map[string]image.Image{}}
	if _, err := service.CreateImage(context.Background(), image.Image{Name: "   "}); err == nil {
		t.Fatal("empty name must fail")
	}
}

func TestUploadImageFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("not found", func(t *testing.T) {
		service := &Service{storeDir: t.TempDir(), images: map[string]image.Image{}}
		if _, err := service.UploadImage(ctx, "img_missing", bytes.NewReader([]byte("x"))); !errors.Is(err, ErrImageNotFound) {
			t.Fatalf("error = %v, want ErrImageNotFound", err)
		}
	})

	t.Run("protected", func(t *testing.T) {
		service := &Service{storeDir: t.TempDir(), images: map[string]image.Image{"img_cirros_0_6_3_x86_64": {ID: "img_cirros_0_6_3_x86_64"}}}
		if _, err := service.UploadImage(ctx, "img_cirros_0_6_3_x86_64", bytes.NewReader([]byte("x"))); !errors.Is(err, ErrImageProtected) {
			t.Fatalf("error = %v, want ErrImageProtected", err)
		}
	})

	t.Run("invalid id", func(t *testing.T) {
		service := &Service{storeDir: t.TempDir(), images: map[string]image.Image{"../escape": {ID: "../escape"}}}
		if _, err := service.UploadImage(ctx, "../escape", bytes.NewReader([]byte("x"))); err == nil || err.Error() != "invalid image id" {
			t.Fatalf("error = %v, want invalid image id", err)
		}
	})

	t.Run("store dir missing", func(t *testing.T) {
		service := &Service{storeDir: filepath.Join(t.TempDir(), "missing"), images: map[string]image.Image{"img_1": {ID: "img_1"}}}
		if _, err := service.UploadImage(ctx, "img_1", bytes.NewReader([]byte("x"))); err == nil {
			t.Fatal("expected create error")
		}
	})

	t.Run("source error", func(t *testing.T) {
		service := &Service{storeDir: t.TempDir(), images: map[string]image.Image{"img_1": {ID: "img_1"}}}
		reader := io.MultiReader(strings.NewReader("partial"), &errorReader{err: errors.New("read failed")})
		if _, err := service.UploadImage(ctx, "img_1", reader); err == nil || err.Error() != "read failed" {
			t.Fatalf("error = %v, want read failed", err)
		}
		if entries, err := os.ReadDir(service.storeDir); err == nil && len(entries) != 0 {
			t.Fatalf("temporary file was not removed: %#v", entries)
		}
	})

	t.Run("rename target is directory", func(t *testing.T) {
		dir := t.TempDir()
		service := &Service{storeDir: dir, images: map[string]image.Image{"img_1": {ID: "img_1"}}}
		if err := os.Mkdir(filepath.Join(dir, "img_1.img"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := service.UploadImage(ctx, "img_1", bytes.NewReader([]byte("x"))); err == nil {
			t.Fatal("expected rename error")
		}
	})
}

func TestUploadImagePreservesMetadata(t *testing.T) {
	dir := t.TempDir()
	service := &Service{storeDir: dir, images: map[string]image.Image{
		"img_1": {
			ID:              "img_1",
			Name:            "base",
			DiskFormat:      "qcow2",
			ContainerFormat: "bare",
			Visibility:      "shared",
			Architecture:    "x86_64",
		},
	}}

	uploaded, err := service.UploadImage(context.Background(), "img_1", bytes.NewReader([]byte("content")))
	if err != nil {
		t.Fatal(err)
	}
	if uploaded.Name != "base" || uploaded.DiskFormat != "qcow2" || uploaded.ContainerFormat != "bare" {
		t.Fatalf("metadata = %#v", uploaded)
	}
	if uploaded.Visibility != "shared" || uploaded.Architecture != "x86_64" {
		t.Fatalf("metadata = %#v", uploaded)
	}
	if uploaded.Status != "active" || uploaded.SizeBytes != int64(len("content")) || uploaded.ChecksumSHA256 != checksumOf("content") {
		t.Fatalf("uploaded = %#v", uploaded)
	}
}

func TestImageOrExistingFillsDefaults(t *testing.T) {
	images := map[string]image.Image{
		"img_1": {
			Name:            "base",
			DiskFormat:      "qcow2",
			ContainerFormat: "bare",
			Visibility:      "public",
			Architecture:    "x86_64",
		},
	}
	got := imageOrExisting(images, "img_1", image.Image{ID: "img_1"})
	if got.Name != "base" || got.DiskFormat != "qcow2" || got.ContainerFormat != "bare" || got.Visibility != "public" || got.Architecture != "x86_64" {
		t.Fatalf("image = %#v", got)
	}
	if got := imageOrExisting(images, "img_missing", image.Image{ID: "img_missing"}); got.Name != "" {
		t.Fatalf("image = %#v", got)
	}
}

func TestDeleteImageFailures(t *testing.T) {
	ctx := context.Background()

	service := &Service{storeDir: t.TempDir(), images: map[string]image.Image{"img_cirros_0_6_3_x86_64": {ID: "img_cirros_0_6_3_x86_64"}}}
	if err := service.DeleteImage(ctx, "img_cirros_0_6_3_x86_64"); !errors.Is(err, ErrImageProtected) {
		t.Fatalf("error = %v, want ErrImageProtected", err)
	}
	if err := service.DeleteImage(ctx, "img_missing"); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("error = %v, want ErrImageNotFound", err)
	}

	service = &Service{storeDir: t.TempDir(), images: map[string]image.Image{}}
	created, err := service.CreateImage(ctx, image.Image{Name: "no-path"})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteImage(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
}
