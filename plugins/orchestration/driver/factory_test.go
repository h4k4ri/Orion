package driver

import "testing"

func TestNewDriverSelectsBackend(t *testing.T) {
	workDir := t.TempDir()
	cases := []struct {
		backend string
		check   func(Driver) bool
	}{
		{"terraform", func(d Driver) bool { _, ok := d.(*TerraformDriver); return ok }},
		{"ansible", func(d Driver) bool { _, ok := d.(*AnsibleDriver); return ok }},
		{"orion", func(d Driver) bool { _, ok := d.(*OrionDriver); return ok }},
	}
	for _, tc := range cases {
		drv, err := NewDriver(tc.backend, Config{Backend: tc.backend, WorkDir: workDir})
		if err != nil {
			t.Fatalf("new %s driver: %v", tc.backend, err)
		}
		if !tc.check(drv) {
			t.Fatalf("unexpected driver type for %s: %T", tc.backend, drv)
		}
	}
}

func TestNewDriverRejectsUnsupportedBackend(t *testing.T) {
	drv, err := NewDriver("pulumi", Config{})
	if err == nil {
		t.Fatal("expected unsupported backend error")
	}
	if drv != nil {
		t.Fatalf("expected nil driver, got %T", drv)
	}
}
