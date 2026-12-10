// Package modules stores the reusable infrastructure module definitions and
// validates them before they are registered.
package modules

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Validation errors.
var (
	ErrNameRequired   = errors.New("module name is required")
	ErrSourceRequired = errors.New("module source is required")
	ErrInvalidVersion = errors.New("module version must be semantic versioning (X.Y.Z)")
)

// Module is a registered module definition.
type Module struct {
	Name         string    `json:"name"`
	Source       string    `json:"source"`
	Version      string    `json:"version,omitempty"`
	RegisteredAt time.Time `json:"registeredAt"`
}

// semverPattern accepts a basic semantic version: MAJOR.MINOR.PATCH with an
// optional prerelease suffix such as "-rc.1".
var semverPattern = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$`)

// Validate checks a module definition: name and source are mandatory and the
// version, when given, must be a basic semantic version. An empty version is
// accepted because the module source can be pinned without a version.
func Validate(name, source, version string) error {
	if name == "" {
		return ErrNameRequired
	}
	if source == "" {
		return ErrSourceRequired
	}
	if version != "" && !semverPattern.MatchString(version) {
		return fmt.Errorf("%w: %q", ErrInvalidVersion, version)
	}
	return nil
}

// Registry holds the registered modules. It is safe for concurrent use.
type Registry struct {
	mu      sync.Mutex
	modules map[string]Module
}

// New returns an empty module registry.
func New() *Registry {
	return &Registry{modules: make(map[string]Module)}
}

// Register validates and stores a module definition. Registering an existing
// name replaces its definition, so corrections are possible.
func (r *Registry) Register(name, source, version string) (Module, error) {
	if err := Validate(name, source, version); err != nil {
		return Module{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	module := Module{Name: name, Source: source, Version: version, RegisteredAt: time.Now().UTC()}
	r.modules[name] = module
	return module, nil
}

// Get returns the registered module definition.
func (r *Registry) Get(name string) (Module, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	module, ok := r.modules[name]
	return module, ok
}

// List returns every registered module ordered by name.
func (r *Registry) List() []Module {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Module, 0, len(r.modules))
	for _, module := range r.modules {
		out = append(out, module)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
