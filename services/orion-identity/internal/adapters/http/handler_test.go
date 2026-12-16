package httpadapter

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/apierror"
	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/services/orion-identity/internal/adapters/catalog"
	"github.com/horizon/orion/services/orion-identity/internal/adapters/memory"
	"github.com/horizon/orion/services/orion-identity/internal/application"
	"github.com/horizon/orion/services/orion-identity/internal/domain"
)

func newTestHandler(t *testing.T) (http.Handler, *memory.Store) {
	t.Helper()
	store := memory.NewStore()
	service := application.NewService(store, catalog.NewStatic(), time.Hour)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewHandler(logger, service).Routes(), store
}

func doRequest(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("X-Subject-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) apierror.Envelope {
	t.Helper()
	var envelope apierror.Envelope
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	return envelope
}

func authenticate(t *testing.T, h http.Handler, body string) domain.AuthenticateResponse {
	t.Helper()
	rec := doRequest(h, http.MethodPost, "/v1/auth/tokens", body, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("authenticate status = %d body = %s", rec.Code, rec.Body.String())
	}
	var response domain.AuthenticateResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode authenticate response: %v", err)
	}
	return response
}

func adminToken(t *testing.T, h http.Handler) string {
	t.Helper()
	response := authenticate(t, h, `{"username":"admin","password":"orion-admin","scope":{"type":"system"}}`)
	return response.Token.Value
}

func projectToken(t *testing.T, h http.Handler) string {
	t.Helper()
	response := authenticate(t, h, `{"username":"admin","password":"orion-admin","scope":{"type":"project","project_id":"proj_admin"}}`)
	return response.Token.Value
}

func TestHealthAndReady(t *testing.T) {
	h, _ := newTestHandler(t)

	for _, path := range []string{"/healthz", "/readyz"} {
		rec := doRequest(h, http.MethodGet, path, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		var payload map[string]string
		if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if payload["status"] == "" {
			t.Fatalf("%s payload = %#v", path, payload)
		}
	}
}

func TestAuthenticateHandler(t *testing.T) {
	h, _ := newTestHandler(t)

	rec := doRequest(h, http.MethodPost, "/v1/auth/tokens", `{"username":"admin","password":"orion-admin","scope":{"type":"system"}}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	headerToken := rec.Header().Get("X-Subject-Token")
	if headerToken == "" {
		t.Fatal("X-Subject-Token header missing")
	}
	var response domain.AuthenticateResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Token.Value != headerToken || response.Token.Actor.Username != "admin" {
		t.Fatalf("response = %#v", response.Token)
	}

	cases := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"invalid json", `{`, http.StatusBadRequest, "invalid_request"},
		{"invalid credentials", `{"username":"admin","password":"wrong","scope":{"type":"system"}}`, http.StatusUnauthorized, "invalid_credentials"},
		{"invalid scope", `{"username":"admin","password":"orion-admin","scope":{"type":"tenant"}}`, http.StatusBadRequest, "invalid_scope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(h, http.MethodPost, "/v1/auth/tokens", tc.body, "")
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if envelope := decodeError(t, rec); envelope.Error.Code != tc.code {
				t.Fatalf("code = %q, want %q", envelope.Error.Code, tc.code)
			}
		})
	}
}

func TestValidateHandler(t *testing.T) {
	h, store := newTestHandler(t)
	token := adminToken(t, h)

	rec := doRequest(h, http.MethodGet, "/v1/auth/tokens", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	if rec := doRequest(h, http.MethodGet, "/v1/auth/tokens", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing header status = %d", rec.Code)
	}
	rec = doRequest(h, http.MethodGet, "/v1/auth/tokens", "", "tok_missing")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown token status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "token_not_found" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}

	expired := domain.TokenRecord{Token: authn.Token{Value: "tok_expired", ExpiresAt: time.Now().Add(-time.Minute)}}
	if err := store.SaveToken(t.Context(), expired); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(h, http.MethodGet, "/v1/auth/tokens", "", "tok_expired")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "token_expired" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
}

func TestLoginHandler(t *testing.T) {
	h, _ := newTestHandler(t)

	rec := doRequest(h, http.MethodPost, "/v1/auth/login", `{"username":"admin","password":"orion-admin"}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Projects []domain.Project `json:"projects"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Projects) != 1 || payload.Projects[0].ID != "proj_admin" {
		t.Fatalf("projects = %#v", payload.Projects)
	}

	if rec := doRequest(h, http.MethodPost, "/v1/auth/login", `{`, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d", rec.Code)
	}
	rec = doRequest(h, http.MethodPost, "/v1/auth/login", `{"username":"admin","password":"wrong"}`, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad credentials status = %d", rec.Code)
	}
}

func TestManagementRequiresSystemAdmin(t *testing.T) {
	h, _ := newTestHandler(t)
	cases := []struct {
		name   string
		method string
		path   string
		status int
		code   string
	}{
		{"missing token", http.MethodGet, "/v1/users/", http.StatusUnauthorized, "missing_subject_token"},
		{"invalid token", http.MethodGet, "/v1/users/", http.StatusUnauthorized, "token_not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			token := ""
			if tc.name == "invalid token" {
				token = "tok_missing"
			}
			rec := doRequest(h, tc.method, tc.path, "", token)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if envelope := decodeError(t, rec); envelope.Error.Code != tc.code {
				t.Fatalf("code = %q, want %q", envelope.Error.Code, tc.code)
			}
		})
	}

	rec := doRequest(h, http.MethodGet, "/v1/users/", "", projectToken(t, h))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("project token status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "forbidden" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
}

func TestUsersCRUD(t *testing.T) {
	h, _ := newTestHandler(t)
	token := adminToken(t, h)

	rec := doRequest(h, http.MethodGet, "/v1/users/", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	var listed struct {
		Users []map[string]string `json:"users"`
		Total int                 `json:"total"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 1 || len(listed.Users) != 1 {
		t.Fatalf("listed = %#v", listed)
	}

	if rec := doRequest(h, http.MethodPost, "/v1/users/", `{`, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d", rec.Code)
	}
	rec = doRequest(h, http.MethodPost, "/v1/users/", `{"username":"alice","password":"secret"}`, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}
	var created struct {
		User struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.User.ID == "" || created.User.Username != "alice" {
		t.Fatalf("created = %#v", created.User)
	}

	rec = doRequest(h, http.MethodPost, "/v1/users/", `{"username":"alice","password":"other"}`, token)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("duplicate status = %d body = %s", rec.Code, rec.Body.String())
	}

	if rec := doRequest(h, http.MethodDelete, "/v1/users/"+created.User.ID, "", token); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
	rec = doRequest(h, http.MethodDelete, "/v1/users/usr_missing", "", token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "user_not_found" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
}

func TestProjectsCRUD(t *testing.T) {
	h, _ := newTestHandler(t)
	token := adminToken(t, h)

	rec := doRequest(h, http.MethodGet, "/v1/projects/", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}

	if rec := doRequest(h, http.MethodPost, "/v1/projects/", `{`, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d", rec.Code)
	}
	rec = doRequest(h, http.MethodPost, "/v1/projects/", `{"name":"engineering"}`, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Project domain.Project `json:"project"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Project.ID == "" || created.Project.Name != "engineering" {
		t.Fatalf("created = %#v", created.Project)
	}
	if rec := doRequest(h, http.MethodPost, "/v1/projects/", `{"name":""}`, token); rec.Code != http.StatusInternalServerError {
		t.Fatalf("empty name status = %d", rec.Code)
	}

	usersRec := doRequest(h, http.MethodGet, "/v1/users/", "", token)
	var users struct {
		Users []map[string]string `json:"users"`
	}
	if err := json.NewDecoder(usersRec.Body).Decode(&users); err != nil {
		t.Fatal(err)
	}
	adminID := users.Users[0]["id"]

	if rec := doRequest(h, http.MethodPost, "/v1/projects/"+created.Project.ID+"/roles", `{`, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid role json status = %d", rec.Code)
	}
	roleBody := func(userID, role string) string {
		return `{"user_id":"` + userID + `","role":"` + role + `"}`
	}
	rec = doRequest(h, http.MethodPost, "/v1/projects/"+created.Project.ID+"/roles", roleBody(adminID, "member"), token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = doRequest(h, http.MethodPost, "/v1/projects/"+created.Project.ID+"/roles", roleBody(adminID, "owner"), token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid role status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "invalid_role" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
	rec = doRequest(h, http.MethodPost, "/v1/projects/"+created.Project.ID+"/roles", roleBody("usr_missing", "member"), token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown user status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "user_not_found" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
	rec = doRequest(h, http.MethodPost, "/v1/projects/proj_missing/roles", roleBody(adminID, "member"), token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown project status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "project_not_found" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}

	if rec := doRequest(h, http.MethodDelete, "/v1/projects/"+created.Project.ID, "", token); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
	rec = doRequest(h, http.MethodDelete, "/v1/projects/proj_missing", "", token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing status = %d", rec.Code)
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "project_not_found" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
}
