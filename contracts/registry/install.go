package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ManifestAPIVersion is the only manifest apiVersion accepted by the
// installer.
const ManifestAPIVersion = "orion.io/v1"

// packageManifest is the on-disk description of an installable package.
// The manifest must describe exactly what is present in the directory: every
// declared contract needs its own definition file and every definition file
// must be declared.
type packageManifest struct {
	APIVersion string          `yaml:"apiVersion"`
	PackageID  string          `yaml:"packageId"`
	Version    string          `yaml:"version"`
	Vendor     string          `yaml:"vendor"`
	Contracts  []manifestEntry `yaml:"contracts"`
}

// manifestEntry declares one contract shipped by the package.
type manifestEntry struct {
	Kind    string `yaml:"kind"`
	Version string `yaml:"version"`
	Type    string `yaml:"type"`
}

// LoadPackageDir loads an installable contract package from a directory.
//
// The directory must contain package.yaml (apiVersion "orion.io/v1",
// packageId, version, vendor and the contract list) plus one *.yaml
// definition file per declared contract, matching by kind and version. A
// definition file without a manifest entry, or a manifest entry without a
// definition file, is an error so the manifest describes exactly what the
// directory contains. The returned package is not installed yet; call
// Registry.Install to validate and publish it.
func LoadPackageDir(dir string) (Package, error) {
	manifestPath := filepath.Join(dir, "package.yaml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return Package{}, fmt.Errorf("registry: read package manifest %s: %w", manifestPath, err)
	}
	var manifest packageManifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		return Package{}, fmt.Errorf("registry: parse package manifest %s: %w", manifestPath, err)
	}
	if manifest.APIVersion != ManifestAPIVersion {
		return Package{}, fmt.Errorf("registry: package manifest %s: unsupported apiVersion %q (want %q)", manifestPath, manifest.APIVersion, ManifestAPIVersion)
	}
	if strings.TrimSpace(manifest.PackageID) == "" {
		return Package{}, fmt.Errorf("registry: package manifest %s: packageId is required", manifestPath)
	}
	if strings.TrimSpace(manifest.Version) == "" {
		return Package{}, fmt.Errorf("registry: package manifest %s: version is required", manifestPath)
	}
	if strings.TrimSpace(manifest.Vendor) == "" {
		return Package{}, fmt.Errorf("registry: package manifest %s: vendor is required", manifestPath)
	}

	// Index the declared contracts by reference and reject duplicate
	// declarations up front.
	entries := make(map[ContractRef]manifestEntry, len(manifest.Contracts))
	for i, e := range manifest.Contracts {
		if strings.TrimSpace(e.Kind) == "" {
			return Package{}, fmt.Errorf("registry: package manifest %s: contracts[%d]: kind is required", manifestPath, i)
		}
		ref := ContractRef{Kind: e.Kind, Version: e.Version}
		if strings.TrimSpace(e.Version) == "" {
			return Package{}, fmt.Errorf("registry: package manifest %s: contracts[%d]: version is required for kind %q", manifestPath, i, e.Kind)
		}
		if !isValidType(e.Type) {
			return Package{}, fmt.Errorf("registry: package manifest %s: contract %s: invalid type %q (must be resource, relationship, service, event or workflow)", manifestPath, ref, e.Type)
		}
		if _, dup := entries[ref]; dup {
			return Package{}, fmt.Errorf("registry: package manifest %s: contract collision: %s is declared twice", manifestPath, ref)
		}
		entries[ref] = e
	}

	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return Package{}, fmt.Errorf("registry: read package directory %s: %w", dir, err)
	}

	pkg := Package{
		ID:       manifest.PackageID,
		Version:  manifest.Version,
		Vendor:   manifest.Vendor,
		Official: false,
	}
	matched := make(map[ContractRef]bool, len(manifest.Contracts))
	for _, dirEntry := range dirEntries {
		name := dirEntry.Name()
		if dirEntry.IsDir() || name == "package.yaml" || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		path := filepath.Join(dir, name)
		def, err := readDefinition(path)
		if err != nil {
			return Package{}, err
		}
		ref, err := resolveDefinitionRef(def, path)
		if err != nil {
			return Package{}, err
		}
		entry, declared := entries[ref]
		if !declared {
			return Package{}, fmt.Errorf("registry: contract file %s defines %s which is not declared in package.yaml", path, ref)
		}
		if matched[ref] {
			return Package{}, fmt.Errorf("registry: contract file %s: %s is already defined by another file", path, ref)
		}
		matched[ref] = true
		pkg.Contracts = append(pkg.Contracts, Contract{
			Kind:       ref.Kind,
			Version:    ref.Version,
			Type:       entry.Type,
			Definition: def,
		})
	}

	// Every declared contract must exist on disk.
	for ref := range entries {
		if !matched[ref] {
			return Package{}, fmt.Errorf("registry: package manifest %s: contract %s has no definition file in %s", manifestPath, ref, dir)
		}
	}
	return pkg, nil
}
