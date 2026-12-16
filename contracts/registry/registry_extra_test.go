package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadPackageDirMissingManifest(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadPackageDir(dir)
	if err == nil {
		t.Fatal("LoadPackageDir accepted a directory without package.yaml")
	}
	if !strings.Contains(err.Error(), "read package manifest") {
		t.Errorf("error %q does not mention the missing manifest", err)
	}
}

func TestLoadPackageDirRejectsInvalidManifest(t *testing.T) {
	const validHeader = `apiVersion: orion.io/v1
packageId: community.example
version: 1.0.0
vendor: Example Community
`
	cases := []struct {
		name     string
		manifest string
		want     string
	}{
		{
			name: "unsupported apiVersion",
			manifest: `apiVersion: orion.io/v2
packageId: community.example
version: 1.0.0
vendor: Example Community
`,
			want: "unsupported apiVersion",
		},
		{
			name: "missing packageId",
			manifest: `apiVersion: orion.io/v1
version: 1.0.0
vendor: Example Community
`,
			want: "packageId is required",
		},
		{
			name: "missing version",
			manifest: `apiVersion: orion.io/v1
packageId: community.example
vendor: Example Community
`,
			want: "version is required",
		},
		{
			name: "missing vendor",
			manifest: `apiVersion: orion.io/v1
packageId: community.example
version: 1.0.0
`,
			want: "vendor is required",
		},
		{
			name:     "contract without kind",
			manifest: validHeader + "contracts:\n  - version: v1\n    type: resource\n",
			want:     "contracts[0]: kind is required",
		},
		{
			name:     "contract without version",
			manifest: validHeader + "contracts:\n  - kind: community.example/widget.item\n    type: resource\n",
			want:     "contracts[0]: version is required",
		},
		{
			name:     "unsupported contract type",
			manifest: validHeader + "contracts:\n  - kind: community.example/widget.item\n    version: v1\n    type: step\n",
			want:     "invalid type",
		},
		{
			name: "duplicate contract",
			manifest: validHeader + `contracts:
  - kind: community.example/widget.item
    version: v1
    type: resource
  - kind: community.example/widget.item
    version: v1
    type: resource
`,
			want: "declared twice",
		},
		{
			name:     "invalid yaml",
			manifest: "apiVersion: [unclosed\n",
			want:     "parse package manifest",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "package.yaml"), tc.manifest)
			_, err := LoadPackageDir(dir)
			if err == nil {
				t.Fatalf("LoadPackageDir accepted a manifest with %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadPackageDirRejectsMalformedDefinitions(t *testing.T) {
	const manifest = `apiVersion: orion.io/v1
packageId: community.example
version: 1.0.0
vendor: Example Community
contracts:
  - kind: community.example/widget.item
    version: v1
    type: resource
`
	newDir := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "package.yaml"), manifest)
		return dir
	}

	t.Run("invalid definition yaml", func(t *testing.T) {
		dir := newDir(t)
		writeFile(t, filepath.Join(dir, "widget.yaml"), "kind: [unclosed\n")
		_, err := LoadPackageDir(dir)
		if err == nil || !strings.Contains(err.Error(), "parse contract file") {
			t.Fatalf("LoadPackageDir error = %v, want a parse contract file error", err)
		}
	})

	t.Run("definition without identity", func(t *testing.T) {
		dir := newDir(t)
		writeFile(t, filepath.Join(dir, "widget.yaml"), "description: anonymous contract\n")
		_, err := LoadPackageDir(dir)
		if err == nil || !strings.Contains(err.Error(), `missing required field "kind"`) {
			t.Fatalf("LoadPackageDir error = %v, want a missing kind error", err)
		}
	})

	t.Run("duplicate definition files", func(t *testing.T) {
		dir := newDir(t)
		body := "kind: community.example/widget.item\nversion: v1\n"
		writeFile(t, filepath.Join(dir, "widget.yaml"), body)
		writeFile(t, filepath.Join(dir, "widget-copy.yaml"), body)
		_, err := LoadPackageDir(dir)
		if err == nil || !strings.Contains(err.Error(), "already defined by another file") {
			t.Fatalf("LoadPackageDir error = %v, want a duplicate definition error", err)
		}
	})
}

func TestInstallRejectsInvalidPackages(t *testing.T) {
	cases := []struct {
		name string
		pkg  Package
		want string
	}{
		{
			name: "missing package id",
			pkg:  Package{},
			want: "package id is required",
		},
		{
			name: "contract without kind",
			pkg: Package{
				ID:        "community.example",
				Contracts: []Contract{{Version: "v1", Type: TypeResource}},
			},
			want: "kind is required",
		},
		{
			name: "contract without version",
			pkg: Package{
				ID:        "community.example",
				Contracts: []Contract{{Kind: "community.example/widget.item", Type: TypeResource}},
			},
			want: "version is required",
		},
		{
			name: "duplicate contract",
			pkg: Package{
				ID: "community.example",
				Contracts: []Contract{
					{Kind: "community.example/widget.item", Version: "v1", Type: TypeResource},
					{Kind: "community.example/widget.item", Version: "v1", Type: TypeResource},
				},
			},
			want: "declared twice by the same package",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			err := r.Install(tc.pkg)
			if err == nil {
				t.Fatalf("Install accepted a package with %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
			if len(r.List()) != 0 || len(r.Packages()) != 0 {
				t.Fatalf("rejected install left state behind: %d contracts, %d packages", len(r.List()), len(r.Packages()))
			}
		})
	}
}

func TestInstallRejectsAlreadyInstalledPackage(t *testing.T) {
	r := New()
	mustInstall(t, r, Package{
		ID:      "community.example",
		Version: "1.0.0",
		Vendor:  "Example Community",
		Contracts: []Contract{
			{Kind: "community.example/widget.item", Version: "v1", Type: TypeResource},
		},
	})

	err := r.Install(Package{
		ID:      "community.example",
		Version: "2.0.0",
		Vendor:  "Example Community",
		Contracts: []Contract{
			{Kind: "community.example/widget.other", Version: "v1", Type: TypeResource},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "already installed") {
		t.Fatalf("second install error = %v, want an already installed error", err)
	}
	if r.Has("community.example/widget.other", "v1") {
		t.Fatal("rejected package registered a contract")
	}
	if len(r.Packages()) != 1 {
		t.Errorf("Packages() = %d, want 1", len(r.Packages()))
	}
}

func TestGetUnknownContract(t *testing.T) {
	_, err := New().Get("orion.io/missing.thing", "v1")
	if err == nil {
		t.Fatal("Get accepted an unregistered contract")
	}
	if !strings.Contains(err.Error(), "contract orion.io/missing.thing@v1 not found") {
		t.Errorf("error %q does not name the missing contract", err)
	}
}

func TestListOrdersVersionsOfSameKind(t *testing.T) {
	r := New()
	mustInstall(t, r, Package{
		ID:      "community.example",
		Version: "1.0.0",
		Vendor:  "Example Community",
		Contracts: []Contract{
			{Kind: "community.example/widget.item", Version: "v2", Type: TypeResource},
			{Kind: "community.example/widget.item", Version: "v1", Type: TypeResource},
		},
	})

	list := r.List()
	if len(list) != 2 {
		t.Fatalf("List() = %d contracts, want 2", len(list))
	}
	if list[0].Version != "v1" || list[1].Version != "v2" {
		t.Fatalf("List() versions = %q, %q; want v1, v2", list[0].Version, list[1].Version)
	}
}

func TestLoadOfficialRejectsUnreadableSpecDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "resources"), "not a directory\n")

	r := New()
	err := r.LoadOfficial(dir)
	if err == nil || !strings.Contains(err.Error(), "read official resources directory") {
		t.Fatalf("LoadOfficial error = %v, want a read directory error", err)
	}
	if len(r.List()) != 0 || len(r.Packages()) != 0 {
		t.Fatalf("failed load left state behind")
	}
}

func TestLoadOfficialReportsUnreadableContractFile(t *testing.T) {
	dir := t.TempDir()
	resources := filepath.Join(dir, "resources")
	if err := os.MkdirAll(resources, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(filepath.Join(resources, "missing.yaml"), filepath.Join(resources, "broken.yaml")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	r := New()
	err := r.LoadOfficial(dir)
	if err == nil || !strings.Contains(err.Error(), "read contract file") {
		t.Fatalf("LoadOfficial error = %v, want a read contract file error", err)
	}
	if len(r.List()) != 0 || len(r.Packages()) != 0 {
		t.Fatalf("failed load left state behind")
	}
}

func TestLoadOfficialRejectsDefinitionsWithoutIdentity(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"empty file", "", `missing required field "kind"`},
		{"non-string version", "kind: orion.io/widget.thing\nversion: 1\n", `missing required field "version"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			resources := filepath.Join(dir, "resources")
			if err := os.MkdirAll(resources, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			writeFile(t, filepath.Join(resources, "widget.yaml"), tc.content)

			r := New()
			err := r.LoadOfficial(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadOfficial error = %v, want %q", err, tc.want)
			}
			if len(r.List()) != 0 || len(r.Packages()) != 0 {
				t.Fatalf("failed load left state behind")
			}
		})
	}
}
