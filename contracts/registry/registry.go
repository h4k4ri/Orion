// Package registry implements the Orion ContractRegistry: the authority that
// defines what can exist — schemas, operations, versions, events and their
// semantics — by installing validated contract packages.
//
// The official namespace "orion.io" is reserved for the official package,
// which is loaded from the specs/v1 directory. Third-party packages install
// contracts under reverse-DNS namespaces and can never redefine a contract
// that already exists: packages are installed atomically and validated
// explicitly by the administrator.
package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Contract types supported by the registry.
const (
	TypeResource     = "resource"
	TypeRelationship = "relationship"
	TypeService      = "service"
	TypeEvent        = "event"
	TypeWorkflow     = "workflow"
)

// OfficialNamespace is the reserved namespace of the official package.
// Only the official package may register kinds under it.
const OfficialNamespace = "orion.io"

// OfficialPackageID is the package id of the official contract package.
const OfficialPackageID = "orion.io"

// ContractRef identifies a contract uniquely by kind and version.
type ContractRef struct {
	Kind    string
	Version string
}

// String renders the reference as "kind@version".
func (r ContractRef) String() string {
	return r.Kind + "@" + r.Version
}

// Contract is a single registered contract.
type Contract struct {
	Kind       string
	Version    string
	Type       string
	PackageID  string
	Definition map[string]interface{}
}

// Package is an installable bundle of contracts. The official package
// (Official: true) carries the specs from the specs/v1 directory; third-party
// packages come from explicitly installed directories.
type Package struct {
	ID        string
	Version   string
	Vendor    string
	Official  bool
	Contracts []Contract
}

// Registry holds the installed contracts and packages. It is safe for
// concurrent use.
type Registry struct {
	mu        sync.RWMutex
	contracts map[ContractRef]Contract
	packages  map[string]Package
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{
		contracts: make(map[ContractRef]Contract),
		packages:  make(map[string]Package),
	}
}

// Get returns the contract registered for kind@version, or an error when it
// is not registered.
func (r *Registry) Get(kind, version string) (Contract, error) {
	ref := ContractRef{Kind: kind, Version: version}
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.contracts[ref]
	if !ok {
		return Contract{}, fmt.Errorf("registry: contract %s not found", ref)
	}
	return c, nil
}

// Has reports whether kind@version is registered.
func (r *Registry) Has(kind, version string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.contracts[ContractRef{Kind: kind, Version: version}]
	return ok
}

// List returns every registered contract ordered by kind, then version.
func (r *Registry) List() []Contract {
	r.mu.RLock()
	defer r.mu.RUnlock()
	refs := make([]ContractRef, 0, len(r.contracts))
	for ref := range r.contracts {
		refs = append(refs, ref)
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Kind != refs[j].Kind {
			return refs[i].Kind < refs[j].Kind
		}
		return refs[i].Version < refs[j].Version
	})
	out := make([]Contract, 0, len(refs))
	for _, ref := range refs {
		out = append(out, r.contracts[ref])
	}
	return out
}

// Packages returns the installed packages ordered by id.
func (r *Registry) Packages() []Package {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.packages))
	for id := range r.packages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Package, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.packages[id])
	}
	return out
}

// Install validates and installs a whole package atomically: either every
// contract of the package is accepted or nothing is installed.
//
// Rules:
//   - the package id is required;
//   - every contract needs a kind, a version and a valid type;
//   - malformed kinds are rejected;
//   - an existing contract is never overwritten: any (kind, version)
//     collision rejects the whole package with an error naming the collision;
//   - kinds in the "orion.io" namespace can only come from the official
//     package;
//   - third-party kinds must use a reverse-DNS namespace.
func (r *Registry) Install(pkg Package) error {
	if strings.TrimSpace(pkg.ID) == "" {
		return fmt.Errorf("registry: package id is required")
	}

	// Stage and validate everything before touching the registry so the
	// install is atomic.
	staged := make([]Contract, 0, len(pkg.Contracts))
	seen := make(map[ContractRef]struct{}, len(pkg.Contracts))
	for i, c := range pkg.Contracts {
		if strings.TrimSpace(c.Kind) == "" {
			return fmt.Errorf("registry: package %q: contract #%d: kind is required", pkg.ID, i)
		}
		ref := ContractRef{Kind: c.Kind, Version: c.Version}
		if strings.TrimSpace(c.Version) == "" {
			return fmt.Errorf("registry: package %q: contract %s: version is required", pkg.ID, ref)
		}
		if !isValidType(c.Type) {
			return fmt.Errorf("registry: package %q: contract %s: invalid type %q (must be resource, relationship, service, event or workflow)", pkg.ID, ref, c.Type)
		}
		if !IsValidKind(c.Kind) {
			return fmt.Errorf("registry: package %q: contract %s: malformed kind %q", pkg.ID, ref, c.Kind)
		}
		if ns := NamespaceOf(c.Kind); ns == OfficialNamespace && !pkg.Official {
			return fmt.Errorf("registry: package %q: contract %s: namespace %q is reserved for the official package; a third-party package cannot register it", pkg.ID, ref, OfficialNamespace)
		}
		if _, dup := seen[ref]; dup {
			return fmt.Errorf("registry: package %q: contract collision: %s is declared twice by the same package", pkg.ID, ref)
		}
		seen[ref] = struct{}{}
		staged = append(staged, Contract{
			Kind:       c.Kind,
			Version:    c.Version,
			Type:       c.Type,
			PackageID:  pkg.ID,
			Definition: c.Definition,
		})
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, installed := r.packages[pkg.ID]; installed {
		return fmt.Errorf("registry: package %q is already installed", pkg.ID)
	}
	for _, c := range staged {
		ref := ContractRef{Kind: c.Kind, Version: c.Version}
		if existing, clash := r.contracts[ref]; clash {
			return fmt.Errorf("registry: contract collision: %s is already registered by package %q", ref, existing.PackageID)
		}
	}
	pkg.Contracts = staged
	for _, c := range staged {
		r.contracts[ContractRef{Kind: c.Kind, Version: c.Version}] = c
	}
	r.packages[pkg.ID] = pkg
	return nil
}

// officialSubdirs maps the specs subdirectories to their contract type.
var officialSubdirs = []struct {
	dir string
	typ string
}{
	{dir: "resources", typ: TypeResource},
	{dir: "relationships", typ: TypeRelationship},
	{dir: "services", typ: TypeService},
	{dir: "events", typ: TypeEvent},
	{dir: "workflows", typ: TypeWorkflow},
}

var versionDirPattern = regexp.MustCompile(`^v\d+$`)

// LoadOfficial loads the official contract package from a specs/v1 directory
// containing the resources/, relationships/, services/, events/ and
// workflows/ subdirectories. Missing subdirectories are skipped; inside them every
// *.yaml file defines one contract whose type is derived from the
// subdirectory. Contracts without kind or version are an error.
//
// Nothing is published when loading fails: everything is staged first and
// installed atomically at the end.
func (r *Registry) LoadOfficial(specsDir string) error {
	version := "v1"
	if base := filepath.Base(filepath.Clean(specsDir)); versionDirPattern.MatchString(base) {
		version = base
	}
	pkg := Package{
		ID:       OfficialPackageID,
		Version:  version,
		Vendor:   OfficialNamespace,
		Official: true,
	}
	for _, sub := range officialSubdirs {
		dirPath := filepath.Join(specsDir, sub.dir)
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("registry: read official %s directory: %w", sub.dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
				continue
			}
			path := filepath.Join(dirPath, entry.Name())
			c, err := contractFromYAML(path, sub.typ)
			if err != nil {
				return err
			}
			pkg.Contracts = append(pkg.Contracts, c)
		}
	}
	return r.Install(pkg)
}

// NamespaceOf returns the namespace of kind (everything before the first
// "/"), or "" when the kind has no namespace.
func NamespaceOf(kind string) string {
	if i := strings.Index(kind, "/"); i >= 0 {
		return kind[:i]
	}
	return ""
}

// Namespace pattern: at least two reverse-DNS labels, e.g. "orion.io" or
// "community.example". Hyphens are allowed inside labels but not at the ends.
var namespacePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// Name pattern: lowercase identifier with optional dotted segments, e.g.
// "storage.volume" or "analytics.pipeline".
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*)*$`)

// IsValidKind reports whether kind has the form namespace/name with a
// reverse-DNS namespace and a valid name.
func IsValidKind(kind string) bool {
	i := strings.Index(kind, "/")
	if i <= 0 || i == len(kind)-1 {
		return false
	}
	ns, name := kind[:i], kind[i+1:]
	return namespacePattern.MatchString(ns) && namePattern.MatchString(name)
}

func isValidType(t string) bool {
	switch t {
	case TypeResource, TypeRelationship, TypeService, TypeEvent, TypeWorkflow:
		return true
	}
	return false
}

// contractFromYAML reads a contract definition file and derives its type.
func contractFromYAML(path, typ string) (Contract, error) {
	def, err := readDefinition(path)
	if err != nil {
		return Contract{}, err
	}
	ref, err := resolveDefinitionRef(def, path)
	if err != nil {
		return Contract{}, err
	}
	return Contract{Kind: ref.Kind, Version: ref.Version, Type: typ, Definition: def}, nil
}

// resolveDefinitionRef extracts the contract kind and version from a
// definition file. Two schemas are accepted: top-level `kind`/`version`
// fields, and the nested form where the top-level `kind` names the spec type
// (for example "ResourceSpec") and the contract identity lives under
// `metadata`. A definition carrying neither is an error.
func resolveDefinitionRef(def map[string]interface{}, path string) (ContractRef, error) {
	kind := optionalString(def, "kind")
	version := optionalString(def, "version")
	if kind == "" || version == "" || !strings.Contains(kind, "/") {
		if metadata, ok := def["metadata"].(map[string]interface{}); ok {
			if k := optionalString(metadata, "kind"); k != "" && (kind == "" || !strings.Contains(kind, "/")) {
				kind = k
			}
			if v := optionalString(metadata, "version"); v != "" && version == "" {
				version = v
			}
		}
	}
	if kind == "" {
		return ContractRef{}, fmt.Errorf("registry: contract file %s: missing required field %q", path, "kind")
	}
	if version == "" {
		return ContractRef{}, fmt.Errorf("registry: contract file %s: missing required field %q for kind %q", path, "version", kind)
	}
	return ContractRef{Kind: kind, Version: version}, nil
}

// optionalString returns def[key] when it is a non-empty string, "" otherwise.
func optionalString(def map[string]interface{}, key string) string {
	raw, ok := def[key]
	if !ok {
		return ""
	}
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// readDefinition parses a YAML file into its full field map.
func readDefinition(path string) (map[string]interface{}, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("registry: read contract file %s: %w", path, err)
	}
	var def map[string]interface{}
	if err := yaml.Unmarshal(raw, &def); err != nil {
		return nil, fmt.Errorf("registry: parse contract file %s: %w", path, err)
	}
	if def == nil {
		def = map[string]interface{}{}
	}
	return def, nil
}
