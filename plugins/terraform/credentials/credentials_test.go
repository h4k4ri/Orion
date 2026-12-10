package credentials

import (
	"reflect"
	"testing"
)

func TestEnvIsSortedAndScopedPerWorkspace(t *testing.T) {
	s := New()
	if s.Has("prod") {
		t.Fatal("empty store reported credentials")
	}
	if got := s.Env("prod"); got != nil {
		t.Errorf("Env on empty store = %v, want nil", got)
	}

	s.Set("prod", map[string]string{"TF_TOKEN_b": "b", "TF_TOKEN_a": "a"})
	s.Set("dev", map[string]string{"TF_TOKEN_c": "c"})

	want := []string{"TF_TOKEN_a=a", "TF_TOKEN_b=b"}
	if got := s.Env("prod"); !reflect.DeepEqual(got, want) {
		t.Errorf("Env(prod) = %v, want %v", got, want)
	}
	if got := s.Env("dev"); !reflect.DeepEqual(got, []string{"TF_TOKEN_c=c"}) {
		t.Errorf("Env(dev) = %v", got)
	}
	if !s.Has("prod") {
		t.Error("Has(prod) = false, want true")
	}

	s.Delete("prod")
	if s.Has("prod") {
		t.Error("credentials survived Delete")
	}
	if got := s.Env("prod"); got != nil {
		t.Errorf("Env(prod) after Delete = %v, want nil", got)
	}
}

func TestSetCopiesTheCallerMap(t *testing.T) {
	s := New()
	values := map[string]string{"TF_TOKEN": "original"}
	s.Set("prod", values)
	values["TF_TOKEN"] = "mutated"

	want := []string{"TF_TOKEN=original"}
	if got := s.Env("prod"); !reflect.DeepEqual(got, want) {
		t.Errorf("Env(prod) = %v, want %v (store must copy the map)", got, want)
	}
}
