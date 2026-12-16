package authn

import (
	"encoding/json"
	"testing"
	"time"
)

func TestHasRole(t *testing.T) {
	cases := []struct {
		name   string
		roles  []Role
		wanted []Role
		expect bool
	}{
		{name: "nil roles", wanted: []Role{RoleAdmin}, expect: false},
		{name: "no wanted", roles: []Role{RoleAdmin}, expect: false},
		{name: "single match", roles: []Role{RoleMember}, wanted: []Role{RoleMember}, expect: true},
		{name: "match in middle", roles: []Role{RoleReader, RoleMember, RoleAdmin}, wanted: []Role{RoleMember}, expect: true},
		{name: "any wanted matches", roles: []Role{RoleReader}, wanted: []Role{RoleAdmin, RoleReader}, expect: true},
		{name: "no match", roles: []Role{RoleReader}, wanted: []Role{RoleAdmin, RoleMember}, expect: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasRole(tc.roles, tc.wanted...); got != tc.expect {
				t.Fatalf("HasRole(%v, %v) = %v, want %v", tc.roles, tc.wanted, got, tc.expect)
			}
		})
	}
}

func TestActorJSONContract(t *testing.T) {
	expires := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	actor := Actor{
		UserID:   "user-1",
		Username: "alice",
		Roles:    []Role{RoleAdmin, RoleReader},
		Scope:    Scope{Type: ScopeTypeProject, ProjectID: "project-9"},
		Expires:  expires,
	}

	encoded, err := json.Marshal(actor)
	if err != nil {
		t.Fatalf("marshal actor: %v", err)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("unmarshal actor fields: %v", err)
	}
	for _, key := range []string{"user_id", "username", "roles", "scope", "expires_at"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("missing actor field %q in %s", key, encoded)
		}
	}

	var scope map[string]any
	if err := json.Unmarshal(raw["scope"], &scope); err != nil {
		t.Fatalf("unmarshal scope: %v", err)
	}
	if scope["type"] != string(ScopeTypeProject) || scope["project_id"] != "project-9" {
		t.Errorf("unexpected project scope: %v", scope)
	}

	systemScope, err := json.Marshal(Scope{Type: ScopeTypeSystem})
	if err != nil {
		t.Fatalf("marshal system scope: %v", err)
	}
	var systemRaw map[string]any
	if err := json.Unmarshal(systemScope, &systemRaw); err != nil {
		t.Fatalf("unmarshal system scope: %v", err)
	}
	if _, ok := systemRaw["project_id"]; ok {
		t.Errorf("system scope must omit project_id: %s", systemScope)
	}
}

func TestTokenJSONContract(t *testing.T) {
	issued := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	token := Token{
		Value: "opaque-token",
		Actor: Actor{
			UserID:   "user-2",
			Username: "bob",
			Roles:    []Role{RoleMember},
			Scope:    Scope{Type: ScopeTypeSystem},
			Expires:  issued.Add(time.Hour),
		},
		Catalog: []CatalogEntry{{
			Name:      "compute",
			Type:      "service",
			PublicURL: "https://compute.example.test",
		}},
		IssuedAt:  issued,
		ExpiresAt: issued.Add(time.Hour),
	}

	encoded, err := json.Marshal(token)
	if err != nil {
		t.Fatalf("marshal token: %v", err)
	}

	var decoded Token
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal token: %v", err)
	}
	if decoded.Value != token.Value || decoded.Actor.UserID != "user-2" {
		t.Fatalf("token roundtrip mismatch: %+v", decoded)
	}
	if len(decoded.Catalog) != 1 || decoded.Catalog[0].PublicURL != token.Catalog[0].PublicURL {
		t.Fatalf("catalog roundtrip mismatch: %+v", decoded.Catalog)
	}
	if !decoded.IssuedAt.Equal(issued) || !decoded.ExpiresAt.Equal(issued.Add(time.Hour)) {
		t.Fatalf("token timestamps mismatch: %+v", decoded)
	}
}
