package pluginmanager

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type archiveEntry struct {
	name     string
	body     string
	typeflag byte
}

func writePluginArchive(t *testing.T, entries []archiveEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin.tar.gz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{Name: entry.name, Mode: 0o755, Typeflag: typeflag}
		if typeflag == tar.TypeReg {
			header.Size = int64(len(entry.body))
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(entry.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func descriptor(t *testing.T, spec Spec) string {
	t.Helper()
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func checksumFor(body, name string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

func validPackageSpec() Spec {
	return Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Vendor: "Orion", Binary: "bin/demo"}
}

func TestCreatePackageValidation(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "demo")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		spec    Spec
		output  string
		wantErr string
	}{
		{
			name:    "invalid spec",
			spec:    Spec{ID: "demo", Version: "1.0.0", Binary: binary},
			output:  filepath.Join(dir, "pkg.tar.gz"),
			wantErr: "plugin name is required",
		},
		{
			name:    "missing output",
			spec:    Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary},
			wantErr: "output is required",
		},
		{
			name:    "missing binary",
			spec:    Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: filepath.Join(dir, "absent")},
			output:  filepath.Join(dir, "pkg.tar.gz"),
			wantErr: "stat plugin binary",
		},
		{
			name:    "binary is directory",
			spec:    Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: dir},
			output:  filepath.Join(dir, "pkg.tar.gz"),
			wantErr: "must be a file",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := CreatePackage(tc.spec, tc.output); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got %v", tc.wantErr, err)
			}
		})
	}

	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary}
	err := CreatePackage(spec, filepath.Join(blocked, "pkg.tar.gz"))
	if err == nil || !strings.Contains(err.Error(), "create package directory") {
		t.Fatalf("expected package directory error, got %v", err)
	}
}

func TestCreatePackageWritesDescriptorAndChecksums(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "demo")
	body := "#!/bin/sh\necho demo\n"
	if err := os.WriteFile(binary, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary, Manifest: "/tmp/manifest.json"}
	output := filepath.Join(dir, "nested", "demo.tar.gz")
	if err := CreatePackage(spec, output); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewReader(gz)
	entries := make(map[string]string)
	for {
		header, err := tw.Next()
		if err != nil {
			break
		}
		data, err := io.ReadAll(tw)
		if err != nil {
			t.Fatal(err)
		}
		entries[header.Name] = string(data)
	}
	var packaged Spec
	if err := json.Unmarshal([]byte(entries[packageDescriptor]), &packaged); err != nil {
		t.Fatalf("descriptor is not valid JSON: %v", err)
	}
	if packaged.Binary != "bin/demo" || packaged.Manifest != "" {
		t.Fatalf("descriptor was not rewritten: %#v", packaged)
	}
	if entries["bin/demo"] != body {
		t.Fatalf("binary was not packaged: %q", entries["bin/demo"])
	}
	if entries["checksums.sha256"] != checksumFor(body, "bin/demo") {
		t.Fatalf("unexpected checksum entry: %q", entries["checksums.sha256"])
	}
}

func TestInstallPackageRejectsUnsafeArchives(t *testing.T) {
	manager := newTestManager(t)
	valid := descriptor(t, validPackageSpec())
	cases := []struct {
		name    string
		entries []archiveEntry
		wantErr string
	}{
		{
			name:    "traversal path",
			entries: []archiveEntry{{name: "../escape", body: "x"}},
			wantErr: "unsafe plugin package path",
		},
		{
			name:    "absolute path",
			entries: []archiveEntry{{name: "/etc/passwd", body: "x"}},
			wantErr: "unsafe plugin package path",
		},
		{
			name:    "root path",
			entries: []archiveEntry{{name: ".", body: "x"}},
			wantErr: "unsafe plugin package path",
		},
		{
			name:    "non regular entry",
			entries: []archiveEntry{{name: "bin/", typeflag: tar.TypeDir}},
			wantErr: "is not a regular file",
		},
		{
			name:    "missing descriptor",
			entries: []archiveEntry{{name: "bin/demo", body: "binary"}},
			wantErr: "decode plugin descriptor",
		},
		{
			name:    "invalid descriptor",
			entries: []archiveEntry{{name: packageDescriptor, body: `{"name":"Demo","version":"1.0.0","binary":"bin/demo"}`}},
			wantErr: "plugin id is required",
		},
		{
			name: "binary outside bin directory",
			entries: []archiveEntry{
				{name: packageDescriptor, body: descriptor(t, Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "demo"})},
				{name: "demo", body: "binary"},
			},
			wantErr: "must be under bin/",
		},
		{
			name: "missing binary",
			entries: []archiveEntry{
				{name: packageDescriptor, body: valid},
			},
			wantErr: "is missing",
		},
		{
			name: "checksum mismatch",
			entries: []archiveEntry{
				{name: packageDescriptor, body: valid},
				{name: "bin/demo", body: "binary"},
				{name: "checksums.sha256", body: checksumFor("other", "bin/demo")},
			},
			wantErr: "checksum verification failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writePluginArchive(t, tc.entries)
			spec, err := manager.InstallPackage(path)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got spec=%#v err=%v", tc.wantErr, spec, err)
			}
			if len(manager.List()) != 0 {
				t.Fatalf("failed package must not be installed: %#v", manager.List())
			}
		})
	}
}

func TestInstallPackageRejectsInvalidInput(t *testing.T) {
	manager := newTestManager(t)
	if _, err := manager.InstallPackage(filepath.Join(t.TempDir(), "absent.tar.gz")); err == nil || !strings.Contains(err.Error(), "open plugin package") {
		t.Fatalf("expected open error, got %v", err)
	}

	plain := filepath.Join(t.TempDir(), "plain.tar.gz")
	if err := os.WriteFile(plain, []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.InstallPackage(plain); err == nil || !strings.Contains(err.Error(), "read plugin package compression") {
		t.Fatalf("expected compression error, got %v", err)
	}
}

func TestInstallPackageRejectsDuplicateInstall(t *testing.T) {
	manager := newTestManager(t)
	path := writePluginArchive(t, []archiveEntry{
		{name: packageDescriptor, body: descriptor(t, validPackageSpec())},
		{name: "bin/demo", body: "binary"},
	})
	if _, err := manager.InstallPackage(path); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.InstallPackage(path); err == nil || !strings.Contains(err.Error(), "is already installed") {
		t.Fatalf("expected duplicate install error, got %v", err)
	}
}

func TestInstallPackageFailsWhenPackageDirectoryIsBlocked(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "plugins.json")
	manager, err := New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath+".d", []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := writePluginArchive(t, []archiveEntry{
		{name: packageDescriptor, body: descriptor(t, validPackageSpec())},
		{name: "bin/demo", body: "binary"},
	})
	if _, err := manager.InstallPackage(path); err == nil || !strings.Contains(err.Error(), "create plugin package directory") {
		t.Fatalf("expected package directory error, got %v", err)
	}
}

func TestInstallPackageAcceptsMissingChecksums(t *testing.T) {
	manager := newTestManager(t)
	path := writePluginArchive(t, []archiveEntry{
		{name: packageDescriptor, body: descriptor(t, validPackageSpec())},
		{name: "bin/demo", body: "binary"},
	})
	spec, err := manager.InstallPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	if spec.ID != "demo" || !strings.HasPrefix(filepath.Base(spec.Binary), "demo") {
		t.Fatalf("unexpected installed spec: %#v", spec)
	}
	if !strings.Contains(spec.Binary, filepath.Join("packages", "demo-1.0.0")) {
		t.Fatalf("binary was not extracted under the package root: %s", spec.Binary)
	}
}

func TestValidateArchivePath(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "regular", path: "bin/demo"},
		{name: "dot prefixed", path: "./bin/demo"},
		{name: "nested", path: "bin/linux/amd64/demo"},
		{name: "empty", path: "", wantErr: true},
		{name: "current directory", path: ".", wantErr: true},
		{name: "parent", path: "..", wantErr: true},
		{name: "parent prefix", path: "../demo", wantErr: true},
		{name: "absolute", path: "/bin/demo", wantErr: true},
		{name: "hidden parent", path: "bin/../../demo", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateArchivePath(tc.path)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateArchivePath(%q) = %v, wantErr=%v", tc.path, err, tc.wantErr)
			}
		})
	}
}

func TestSafePackageName(t *testing.T) {
	cases := map[string]string{
		"demo-1.0.0":   "demo-1.0.0",
		"demo 1/0.0":   "demo_1_0.0",
		"demo:café":    "demo_caf_",
		"already_safe": "already_safe",
	}
	for input, want := range cases {
		if got := safePackageName(input); got != want {
			t.Fatalf("safePackageName(%q) = %q, want %q", input, got, want)
		}
	}
}
