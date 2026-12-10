package modules

import (
	"errors"
	"testing"
)

func TestValidateChecksMandatoryFieldsAndVersion(t *testing.T) {
	valid := []struct{ name, source, version string }{
		{"network", "git::https://example.com/modules/network.git", "1.0.0"},
		{"network", "terraform.io/modules/example/network/aws", "0.3.1-rc.2"},
		{"network", "./modules/network", ""},
	}
	for _, c := range valid {
		if err := Validate(c.name, c.source, c.version); err != nil {
			t.Errorf("Validate(%q, %q, %q) = %v, want nil", c.name, c.source, c.version, err)
		}
	}

	invalid := []struct {
		name, source, version string
		want                  error
	}{
		{"", "source", "1.0.0", ErrNameRequired},
		{"network", "", "1.0.0", ErrSourceRequired},
		{"network", "source", "1.0", ErrInvalidVersion},
		{"network", "source", "v1.0.0", ErrInvalidVersion},
		{"network", "source", "latest", ErrInvalidVersion},
	}
	for _, c := range invalid {
		err := Validate(c.name, c.source, c.version)
		if !errors.Is(err, c.want) {
			t.Errorf("Validate(%q, %q, %q) = %v, want %v", c.name, c.source, c.version, err, c.want)
		}
	}
}

func TestRegisterStoresValidatedModules(t *testing.T) {
	r := New()

	if _, err := r.Register("network", "", "1.0.0"); !errors.Is(err, ErrSourceRequired) {
		t.Errorf("Register without source error = %v, want ErrSourceRequired", err)
	}
	if _, err := r.Register("network", "source", "1.0"); !errors.Is(err, ErrInvalidVersion) {
		t.Errorf("Register with bad version error = %v, want ErrInvalidVersion", err)
	}
	if len(r.List()) != 0 {
		t.Fatalf("invalid registrations left %d modules behind", len(r.List()))
	}

	stored, err := r.Register("network", "git::https://example.com/network.git", "1.2.3")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if stored.Name != "network" || stored.Source != "git::https://example.com/network.git" || stored.Version != "1.2.3" {
		t.Errorf("module = %+v", stored)
	}
	if stored.RegisteredAt.IsZero() {
		t.Error("RegisteredAt was not set")
	}

	got, ok := r.Get("network")
	if !ok || got.Version != "1.2.3" {
		t.Errorf("Get(network) = %+v, %v", got, ok)
	}
	if _, ok := r.Get("missing"); ok {
		t.Error("Get(missing) reported an existing module")
	}

	if _, err := r.Register("vpc", "source", ""); err != nil {
		t.Fatalf("Register without version: %v", err)
	}
	listed := r.List()
	if len(listed) != 2 || listed[0].Name != "network" || listed[1].Name != "vpc" {
		t.Errorf("List() = %+v, want modules ordered by name", listed)
	}
}
