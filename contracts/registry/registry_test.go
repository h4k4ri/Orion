package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustInstall(t *testing.T, r *Registry, pkg Package) {
	t.Helper()
	if err := r.Install(pkg); err != nil {
		t.Fatalf("Install(%s): %v", pkg.ID, err)
	}
}

// TestLoadOfficialFromSpecsDir loads the official specs directory relative to
// the test directory. Missing services/events subdirectories are tolerated,
// but everything present must be loaded with the type derived from its
// subdirectory.
func TestLoadOfficialFromSpecsDir(t *testing.T) {
	r := New()
	if err := r.LoadOfficial("../specs/v1"); err != nil {
		t.Fatalf("LoadOfficial(../specs/v1): %v", err)
	}

	c, err := r.Get("orion.io/storage.volume", "v1")
	if err != nil {
		t.Fatalf("Get(orion.io/storage.volume@v1): %v", err)
	}
	if c.Type != TypeResource {
		t.Errorf("Type = %q, want %q", c.Type, TypeResource)
	}
	if c.PackageID != OfficialPackageID {
		t.Errorf("PackageID = %q, want %q", c.PackageID, OfficialPackageID)
	}
	if c.Definition["kind"] != "orion.io/storage.volume" {
		t.Errorf("Definition[kind] = %v, want orion.io/storage.volume", c.Definition["kind"])
	}
	if !r.Has("orion.io/storage.volume", "v1") {
		t.Error("Has(orion.io/storage.volume@v1) = false, want true")
	}

	// A relationship tracked in the repository must be loaded as well.
	if _, err := r.Get("orion.io/storage.attachment", "v1"); err != nil {
		t.Errorf("Get(orion.io/storage.attachment@v1): %v", err)
	}

	list := r.List()
	if len(list) < 15 { // 14 resources + 1 relationship are tracked in specs/v1
		t.Fatalf("List() has %d contracts, want at least 15", len(list))
	}
	for i := 1; i < len(list); i++ {
		prev, cur := list[i-1], list[i]
		if prev.Kind > cur.Kind || (prev.Kind == cur.Kind && prev.Version > cur.Version) {
			t.Fatalf("List() not sorted at %d: %s before %s", i, prev.Kind+"@"+prev.Version, cur.Kind+"@"+cur.Version)
		}
	}

	// If the other spec subdirectories exist with YAML contracts, they must
	// be loaded with their derived type. Absence is fine.
	for _, sub := range []struct{ dir, typ string }{
		{"services", TypeService},
		{"events", TypeEvent},
	} {
		entries, err := os.ReadDir(filepath.Join("../specs/v1", sub.dir))
		if err != nil {
			continue
		}
		hasYAML := false
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
				hasYAML = true
				break
			}
		}
		if !hasYAML {
			continue
		}
		found := false
		for _, c := range list {
			if c.Type == sub.typ {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("specs/v1/%s has YAML contracts but no %s contract was loaded", sub.dir, sub.typ)
		}
	}

	pkgs := r.Packages()
	if len(pkgs) != 1 {
		t.Fatalf("Packages() = %d packages, want 1", len(pkgs))
	}
	if pkgs[0].ID != OfficialPackageID || !pkgs[0].Official {
		t.Errorf("official package = %+v, want id %q with Official true", pkgs[0], OfficialPackageID)
	}
	if len(pkgs[0].Contracts) != len(list) {
		t.Errorf("official package has %d contracts, registry has %d", len(pkgs[0].Contracts), len(list))
	}
}

// thirdPartyDir writes a valid third-party package into a temp directory.
func thirdPartyDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.yaml"), `apiVersion: orion.io/v1
packageId: community.example
version: 1.0.0
vendor: Example Community
contracts:
  - kind: community.example/analytics.pipeline
    version: v1
    type: service
`)
	writeFile(t, filepath.Join(dir, "analytics.yaml"), `kind: community.example/analytics.pipeline
version: v1
type: service
description: Analytics pipeline contract
operations:
  - name: run
    description: Run the pipeline
`)
	return dir
}

func TestInstallThirdPartyPackage(t *testing.T) {
	pkg, err := LoadPackageDir(thirdPartyDir(t))
	if err != nil {
		t.Fatalf("LoadPackageDir: %v", err)
	}
	if pkg.ID != "community.example" || pkg.Version != "1.0.0" || pkg.Official {
		t.Fatalf("loaded package = %+v, want community.example/1.0.0 non-official", pkg)
	}
	if pkg.Vendor != "Example Community" {
		t.Errorf("Vendor = %q, want Example Community", pkg.Vendor)
	}

	r := New()
	mustInstall(t, r, pkg)

	c, err := r.Get("community.example/analytics.pipeline", "v1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if c.Type != TypeService {
		t.Errorf("Type = %q, want %q", c.Type, TypeService)
	}
	if c.PackageID != "community.example" {
		t.Errorf("PackageID = %q, want community.example", c.PackageID)
	}
	if c.Definition["description"] != "Analytics pipeline contract" {
		t.Errorf("Definition[description] = %v", c.Definition["description"])
	}

	found := false
	for _, item := range r.List() {
		if item.Kind == "community.example/analytics.pipeline" && item.Version == "v1" {
			found = true
		}
	}
	if !found {
		t.Error("List() does not contain community.example/analytics.pipeline@v1")
	}
	pkgs := r.Packages()
	if len(pkgs) != 1 || pkgs[0].ID != "community.example" || pkgs[0].Official {
		t.Errorf("Packages() = %+v, want single non-official community.example", pkgs)
	}
}

func TestInstallRejectsThirdPartyOfficialKind(t *testing.T) {
	r := New()
	pkg := Package{
		ID:       "evil.example",
		Version:  "9.9.9",
		Vendor:   "Evil Corp",
		Official: false,
		Contracts: []Contract{
			{Kind: "orion.io/storage.volume", Version: "v9", Type: TypeResource},
		},
	}
	err := r.Install(pkg)
	if err == nil {
		t.Fatal("third-party package registering orion.io/storage.volume@v9 was accepted")
	}
	if !strings.Contains(err.Error(), "orion.io") && !strings.Contains(err.Error(), "official") {
		t.Errorf("error %q does not mention the reserved namespace", err)
	}
	if r.Has("orion.io/storage.volume", "v9") {
		t.Fatal("rejected contract was installed")
	}
	if len(r.Packages()) != 0 {
		t.Fatalf("registry is not empty after rejected install: %+v", r.Packages())
	}
}

func TestInstallRejectsCollisionAndKeepsOriginal(t *testing.T) {
	r := New()
	first := Package{
		ID:      "first.example",
		Version: "1.0.0",
		Vendor:  "First",
		Contracts: []Contract{
			{
				Kind:       "community.example/widget.item",
				Version:    "v1",
				Type:       TypeResource,
				Definition: map[string]interface{}{"owner": "first"},
			},
		},
	}
	mustInstall(t, r, first)

	second := Package{
		ID:      "second.example",
		Version: "1.0.0",
		Vendor:  "Second",
		Contracts: []Contract{
			{
				Kind:       "community.example/widget.item",
				Version:    "v1",
				Type:       TypeResource,
				Definition: map[string]interface{}{"owner": "second"},
			},
		},
	}
	err := r.Install(second)
	if err == nil {
		t.Fatal("colliding package was accepted")
	}
	if !strings.Contains(err.Error(), "collision") {
		t.Errorf("error %q does not name the collision", err)
	}
	if !strings.Contains(err.Error(), "community.example/widget.item@v1") {
		t.Errorf("error %q does not name the colliding contract", err)
	}

	// The first contract wins and stays intact; the second package is not
	// partially installed.
	c, err := r.Get("community.example/widget.item", "v1")
	if err != nil {
		t.Fatalf("Get after rejected install: %v", err)
	}
	if c.PackageID != "first.example" {
		t.Errorf("PackageID = %q, want first.example", c.PackageID)
	}
	if c.Definition["owner"] != "first" {
		t.Errorf("Definition[owner] = %v, want first", c.Definition["owner"])
	}
	if len(r.Packages()) != 1 {
		t.Errorf("Packages() = %d, want 1 (second package must not be installed)", len(r.Packages()))
	}
}

func TestInstallRejectsInvalidNamespace(t *testing.T) {
	for _, kind := range []string{"Foo/bar", "example/kind"} {
		r := New()
		pkg := Package{
			ID:        "bad.example",
			Version:   "1.0.0",
			Vendor:    "Bad",
			Contracts: []Contract{{Kind: kind, Version: "v1", Type: TypeResource}},
		}
		err := r.Install(pkg)
		if err == nil {
			t.Errorf("kind %q was accepted", kind)
			continue
		}
		if !strings.Contains(err.Error(), kind) {
			t.Errorf("error %q does not name the invalid kind %q", err, kind)
		}
		if r.Has(kind, "v1") || len(r.Packages()) != 0 {
			t.Errorf("rejected package left state behind: %+v", r.Packages())
		}
	}
}

// TestLoadOfficialInternalCollisionIsAtomic creates two spec files with the
// same kind and version: LoadOfficial must fail and publish nothing.
func TestLoadOfficialInternalCollisionIsAtomic(t *testing.T) {
	dir := t.TempDir()
	resources := filepath.Join(dir, "resources")
	if err := os.MkdirAll(resources, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFile(t, filepath.Join(resources, "alpha.yaml"), `kind: orion.io/dup.thing
version: v1
description: first definition
`)
	writeFile(t, filepath.Join(resources, "beta.yaml"), `kind: orion.io/dup.thing
version: v1
description: colliding definition
`)

	r := New()
	err := r.LoadOfficial(dir)
	if err == nil {
		t.Fatal("LoadOfficial accepted an internal collision")
	}
	if !strings.Contains(err.Error(), "collision") {
		t.Errorf("error %q does not name the collision", err)
	}
	if len(r.List()) != 0 || len(r.Packages()) != 0 {
		t.Fatalf("registry has partial state: %d contracts, %d packages", len(r.List()), len(r.Packages()))
	}
	if r.Has("orion.io/dup.thing", "v1") {
		t.Fatal("colliding contract was installed")
	}
}

func TestLoadPackageDirMissingDefinitionFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.yaml"), `apiVersion: orion.io/v1
packageId: community.example
version: 1.0.0
vendor: Example Community
contracts:
  - kind: community.example/missing.thing
    version: v1
    type: resource
`)
	if _, err := LoadPackageDir(dir); err == nil {
		t.Fatal("manifest without definition file was accepted")
	}
}

func TestLoadPackageDirUndeclaredFile(t *testing.T) {
	dir := thirdPartyDir(t)
	writeFile(t, filepath.Join(dir, "rogue.yaml"), `kind: community.example/rogue.thing
version: v1
type: resource
`)
	_, err := LoadPackageDir(dir)
	if err == nil {
		t.Fatal("definition file without manifest entry was accepted")
	}
	if !strings.Contains(err.Error(), "not declared") {
		t.Errorf("error %q does not mention the undeclared contract", err)
	}
}

// TestLoadOfficialLoadsWorkflowContracts checks that the official specs
// workflows/ subdirectory is loaded with the "workflow" contract type: the
// registry must expose every automation.* workflow with Type "workflow".
func TestLoadOfficialLoadsWorkflowContracts(t *testing.T) {
	r := New()
	if err := r.LoadOfficial("../specs/v1"); err != nil {
		t.Fatalf("LoadOfficial(../specs/v1): %v", err)
	}

	kinds := []string{
		"orion.io/automation.stack",
		"orion.io/automation.workspace",
		"orion.io/automation.plan",
		"orion.io/automation.execution",
		"orion.io/automation.state",
		"orion.io/automation.module",
	}
	for _, kind := range kinds {
		c, err := r.Get(kind, "v1")
		if err != nil {
			t.Fatalf("Get(%s@v1): %v", kind, err)
		}
		if c.Type != TypeWorkflow {
			t.Errorf("%s@v1 Type = %q, want %q", kind, c.Type, TypeWorkflow)
		}
		if c.PackageID != OfficialPackageID {
			t.Errorf("%s@v1 PackageID = %q, want %q", kind, c.PackageID, OfficialPackageID)
		}
		if c.Definition["kind"] != kind {
			t.Errorf("%s@v1 Definition[kind] = %v", kind, c.Definition["kind"])
		}
	}
}

// TestLoadPackageDirAcceptsWorkflowType installs a third-party package whose
// contract type is "workflow": LoadPackageDir must accept the type and the
// registry must keep it as declared.
func TestLoadPackageDirAcceptsWorkflowType(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.yaml"), `apiVersion: orion.io/v1
packageId: community.example
version: 1.0.0
vendor: Example Community
contracts:
  - kind: community.example/deploy.pipeline
    version: v1
    type: workflow
`)
	writeFile(t, filepath.Join(dir, "pipeline.yaml"), `kind: community.example/deploy.pipeline
version: v1
description: Deploy pipeline workflow
operations:
  - name: run
    description: Run the pipeline
`)

	pkg, err := LoadPackageDir(dir)
	if err != nil {
		t.Fatalf("LoadPackageDir: %v", err)
	}
	if len(pkg.Contracts) != 1 {
		t.Fatalf("loaded %d contracts, want 1", len(pkg.Contracts))
	}
	if pkg.Contracts[0].Type != TypeWorkflow {
		t.Errorf("Type = %q, want %q", pkg.Contracts[0].Type, TypeWorkflow)
	}

	r := New()
	mustInstall(t, r, pkg)
	c, err := r.Get("community.example/deploy.pipeline", "v1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if c.Type != TypeWorkflow {
		t.Errorf("registered Type = %q, want %q", c.Type, TypeWorkflow)
	}

	// Any other type string is still rejected with the supported list.
	bad := Package{
		ID:      "bad.example",
		Version: "1.0.0",
		Vendor:  "Bad",
		Contracts: []Contract{
			{Kind: "community.example/bad.thing", Version: "v1", Type: "step"},
		},
	}
	if err := r.Install(bad); err == nil {
		t.Fatal(`contract type "step" was accepted`)
	} else if !strings.Contains(err.Error(), "workflow") {
		t.Errorf("error %q does not list the supported types", err)
	}
}

func TestKindHelpers(t *testing.T) {
	valid := []string{
		"orion.io/storage.volume",
		"community.example/analytics.pipeline",
		"example-team.v2/widget.item.extra",
	}
	for _, kind := range valid {
		if !IsValidKind(kind) {
			t.Errorf("IsValidKind(%q) = false, want true", kind)
		}
	}
	invalid := []string{
		"",
		"nodot",
		"Foo/bar",
		"example/kind",
		"orion.io/",
		"/name",
		"a/b/c",
		"-bad.example/name",
	}
	for _, kind := range invalid {
		if IsValidKind(kind) {
			t.Errorf("IsValidKind(%q) = true, want false", kind)
		}
	}
	if ns := NamespaceOf("orion.io/storage.volume"); ns != "orion.io" {
		t.Errorf("NamespaceOf = %q, want orion.io", ns)
	}
	if ns := NamespaceOf("novalue"); ns != "" {
		t.Errorf("NamespaceOf = %q, want empty", ns)
	}
}

// TestLoadOfficialNestedMetadataSchema covers specs using the nested schema
// (kind: ResourceSpec with metadata.kind/metadata.version) and the required
// error when a definition carries no kind/version at all.
func TestLoadOfficialNestedMetadataSchema(t *testing.T) {
	dir := t.TempDir()
	resources := filepath.Join(dir, "resources")
	if err := os.MkdirAll(resources, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFile(t, filepath.Join(resources, "nested.yaml"), `apiVersion: orion.io/v1
kind: ResourceSpec
metadata:
  kind: orion.io/nested.thing
  version: v1
  displayName: Nested
spec:
  fields:
    name:
      type: string
`)

	r := New()
	if err := r.LoadOfficial(dir); err != nil {
		t.Fatalf("LoadOfficial: %v", err)
	}
	c, err := r.Get("orion.io/nested.thing", "v1")
	if err != nil {
		t.Fatalf("Get(orion.io/nested.thing@v1): %v", err)
	}
	if c.Type != TypeResource {
		t.Errorf("Type = %q, want %q", c.Type, TypeResource)
	}
	if c.Definition["kind"] != "ResourceSpec" {
		t.Errorf("Definition[kind] = %v, want the full map preserved (ResourceSpec)", c.Definition["kind"])
	}
	md, ok := c.Definition["metadata"].(map[string]interface{})
	if !ok || md["kind"] != "orion.io/nested.thing" {
		t.Errorf("Definition[metadata] = %v, want nested identity preserved", c.Definition["metadata"])
	}

	// A definition with neither kind nor version anywhere is an error and
	// must leave the registry untouched.
	bad := t.TempDir()
	badResources := filepath.Join(bad, "resources")
	if err := os.MkdirAll(badResources, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFile(t, filepath.Join(badResources, "anonymous.yaml"), "description: no identity\n")
	empty := New()
	if err := empty.LoadOfficial(bad); err == nil {
		t.Fatal("definition without kind/version was accepted")
	} else if !strings.Contains(err.Error(), "kind") {
		t.Errorf("error %q does not mention the missing kind", err)
	}
	if len(empty.List()) != 0 || len(empty.Packages()) != 0 {
		t.Fatalf("registry has partial state after failed load")
	}
}
