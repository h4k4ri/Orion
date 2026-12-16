package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type fakeKeycloak struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	kid    string
	tokens []url.Values
}

func (f *fakeKeycloak) signIDToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": f.kid})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (f *fakeKeycloak) validClaims() map[string]any {
	now := time.Now()
	return map[string]any{
		"iss":    f.srv.URL,
		"aud":    "client-1",
		"sub":    "subject-1",
		"exp":    now.Add(5 * time.Minute).Unix(),
		"iat":    now.Unix(),
		"email":  "alice@example.com",
		"name":   "Alice Example",
		"groups": []string{"admins"},
	}
}

func (f *fakeKeycloak) jwks() []byte {
	e := big.NewInt(int64(f.key.PublicKey.E))
	payload, _ := json.Marshal(map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"kid": f.kid,
			"use": "sig",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(f.key.PublicKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(e.Bytes()),
		}},
	})
	return payload
}

func newFakeKeycloak(t *testing.T) *fakeKeycloak {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	f := &fakeKeycloak{key: key, kid: "test-key"}

	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)

	discovery := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/realms/test/protocol/openid-connect/auth",
			"token_endpoint":                        f.srv.URL + "/realms/test/protocol/openid-connect/token",
			"userinfo_endpoint":                     f.srv.URL + "/realms/test/protocol/openid-connect/userinfo",
			"jwks_uri":                              f.srv.URL + "/realms/test/protocol/openid-connect/certs",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}
	mux.HandleFunc("/.well-known/openid-configuration", discovery)
	mux.HandleFunc("/realms/test/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL + "/realms/test",
			"authorization_endpoint":                f.srv.URL + "/realms/test/protocol/openid-connect/auth",
			"token_endpoint":                        f.srv.URL + "/realms/test/protocol/openid-connect/token",
			"userinfo_endpoint":                     f.srv.URL + "/realms/test/protocol/openid-connect/userinfo",
			"jwks_uri":                              f.srv.URL + "/realms/test/protocol/openid-connect/certs",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})

	mux.HandleFunc("/realms/test/protocol/openid-connect/certs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(f.jwks())
	})

	mux.HandleFunc("/realms/test/protocol/openid-connect/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") == "client_credentials" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"admin-token","token_type":"Bearer","expires_in":300}`))
			return
		}
		switch r.Form.Get("code") {
		case "boom":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		case "bad-id-token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "access-bad",
				"token_type":   "Bearer",
				"expires_in":   300,
				"id_token":     "not-a-jwt",
			})
			return
		case "bad-claims":
			claims := f.validClaims()
			claims["groups"] = "not-a-list"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "access-bad-claims",
				"token_type":   "Bearer",
				"expires_in":   300,
				"id_token":     f.signIDToken(t, claims),
			})
			return
		case "no-id-token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "access-no-id",
				"token_type":    "Bearer",
				"expires_in":    300,
				"refresh_token": "refresh-1",
			})
			return
		}
		if r.Form.Get("refresh_token") == "boom" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "access-1",
			"token_type":    "Bearer",
			"expires_in":    300,
			"refresh_token": "refresh-1",
			"id_token":      f.signIDToken(t, f.validClaims()),
		})
	})

	mux.HandleFunc("/realms/test/protocol/openid-connect/userinfo", func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch token {
		case "rejected":
			w.WriteHeader(http.StatusUnauthorized)
		case "bad-claims":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sub":"subject-1","groups":"not-a-list"}`))
		case "bad-json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":                "subject-1",
				"email":              "alice@example.com",
				"name":               "Alice Example",
				"given_name":         "Alice",
				"family_name":        "Example",
				"preferred_username": "alice",
				"groups":             []string{"admins"},
			})
		}
	})

	mux.HandleFunc("/admin/realms/test/users", func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") {
		case "admin-ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"u1","username":"alice"},{"id":"u2","username":"bob"}]`))
		case "admin-badjson":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})

	mux.HandleFunc("/admin/realms/test/groups", func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") {
		case "admin-ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"g1","name":"admins"}]`))
		case "admin-badjson":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})

	return f
}

func configureKeycloak(t *testing.T, f *fakeKeycloak) {
	t.Helper()
	prevURL, prevRealm, prevClientID := _keycloakURL, _realm, _clientID
	prevSecret, prevRedirect := _clientSecret, _redirectURL
	prevConfig, prevVerifier, prevProvider := _oauth2Config, _verifier, _provider
	prevAdminToken, prevAdminExpiry := _adminToken, _adminExpiry
	t.Cleanup(func() {
		_keycloakURL, _realm, _clientID = prevURL, prevRealm, prevClientID
		_clientSecret, _redirectURL = prevSecret, prevRedirect
		_oauth2Config, _verifier, _provider = prevConfig, prevVerifier, prevProvider
		_adminToken, _adminExpiry = prevAdminToken, prevAdminExpiry
	})

	_keycloakURL = f.srv.URL
	_realm = "test"
	_clientID = "client-1"
	_clientSecret = "secret-1"
	_redirectURL = "https://app.example/cb"
	_adminToken = ""
	_adminExpiry = time.Time{}

	provider, err := oidc.NewProvider(context.Background(), f.srv.URL)
	if err != nil {
		t.Fatalf("create provider: %v", err)
	}
	_provider = provider
	_oauth2Config = &oauth2.Config{
		ClientID:     _clientID,
		ClientSecret: _clientSecret,
		RedirectURL:  _redirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email", "groups"},
	}
	_verifier = provider.Verifier(&oidc.Config{ClientID: _clientID})
}

func closedKeycloakEndpoint(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return "http://" + addr
}

func TestSetupProvider(t *testing.T) {
	f := newFakeKeycloak(t)
	prevURL, prevRealm, prevClientID := _keycloakURL, _realm, _clientID
	prevConfig, prevVerifier, prevProvider := _oauth2Config, _verifier, _provider
	t.Cleanup(func() {
		_keycloakURL, _realm, _clientID = prevURL, prevRealm, prevClientID
		_oauth2Config, _verifier, _provider = prevConfig, prevVerifier, prevProvider
	})
	_keycloakURL, _realm, _clientID = f.srv.URL, "test", "client-1"
	_provider, _oauth2Config, _verifier = nil, nil, nil

	if err := setupProvider(context.Background()); err != nil {
		t.Fatalf("setupProvider: %v", err)
	}
	if _provider == nil || _oauth2Config == nil || _verifier == nil {
		t.Fatalf("provider state incomplete: provider=%v config=%v verifier=%v", _provider, _oauth2Config, _verifier)
	}
	if _oauth2Config.Endpoint.TokenURL != f.srv.URL+"/realms/test/protocol/openid-connect/token" {
		t.Fatalf("token endpoint = %q", _oauth2Config.Endpoint.TokenURL)
	}

	_keycloakURL = closedKeycloakEndpoint(t)
	if err := setupProvider(context.Background()); err == nil {
		t.Fatal("expected error for unreachable provider")
	}
}

func TestNewMux(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)
	mux := newMux()

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("users status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/authorize", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("authorize status = %d", rec.Code)
	}
}

func TestHandleOIDCDiscoveryKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	rec := httptest.NewRecorder()
	handleOIDCDiscovery(rec, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["issuer"] != f.srv.URL+"/realms/test" {
		t.Fatalf("issuer = %v", body["issuer"])
	}
	if body["jwks_uri"] != f.srv.URL+"/realms/test/protocol/openid-connect/certs" {
		t.Fatalf("jwks_uri = %v", body["jwks_uri"])
	}
}

func TestHandleJWKSKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	t.Run("success", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		keys, ok := body["keys"].([]any)
		if !ok || len(keys) != 1 {
			t.Fatalf("keys = %v", body["keys"])
		}
	})

	t.Run("upstream error", func(t *testing.T) {
		_keycloakURL = f.srv.URL + "/missing"
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("transport error", func(t *testing.T) {
		_keycloakURL = closedKeycloakEndpoint(t)
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid URL", func(t *testing.T) {
		_keycloakURL = "://bad"
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestHandleAuthorizeKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	wrongCases := []url.Values{
		{},
		{"client_id": {"other"}, "redirect_uri": {"https://app.example/cb"}, "response_type": {"code"}},
		{"client_id": {"client-1"}, "redirect_uri": {"https://evil.example/cb"}, "response_type": {"code"}},
		{"client_id": {"client-1"}, "redirect_uri": {"https://app.example/cb"}, "response_type": {"token"}},
	}
	for i, query := range wrongCases {
		rec := httptest.NewRecorder()
		handleAuthorize(rec, httptest.NewRequest(http.MethodGet, "/authorize?"+query.Encode(), nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d: status = %d body=%q", i, rec.Code, rec.Body.String())
		}
	}

	query := url.Values{
		"client_id":     {"client-1"},
		"redirect_uri":  {"https://app.example/cb"},
		"response_type": {"code"},
		"state":         {"state-1"},
		"scope":         {"openid profile"},
		"nonce":         {"nonce-1"},
	}
	rec := httptest.NewRecorder()
	handleAuthorize(rec, httptest.NewRequest(http.MethodGet, "/authorize?"+query.Encode(), nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
	}
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	if location.Path != "/realms/test/protocol/openid-connect/auth" {
		t.Fatalf("location = %s", location)
	}
	got := location.Query()
	if got.Get("redirect_uri") != "https://app.example/cb" || got.Get("state") != "state-1" || got.Get("scope") != "openid profile" || got.Get("nonce") != "nonce-1" {
		t.Fatalf("query = %v", got)
	}

	noState := url.Values{
		"client_id":     {"client-1"},
		"redirect_uri":  {"https://app.example/cb"},
		"response_type": {"code"},
	}
	rec = httptest.NewRecorder()
	handleAuthorize(rec, httptest.NewRequest(http.MethodGet, "/authorize?"+noState.Encode(), nil))
	location, err = url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	if _, ok := location.Query()["state"]; ok {
		t.Fatalf("unexpected state in %s", location)
	}
}

func TestHandleTokenKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	form := func(values url.Values) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req
	}

	t.Run("method not allowed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleToken(rec, httptest.NewRequest(http.MethodGet, "/token", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("malformed form", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader("%zz"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid client credentials", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"client_id":     {"client-1"},
			"client_secret": {"wrong"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("missing code", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("exchange failure", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"boom"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("success verifies ID token and returns tokens", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"code-1"},
			"code_verifier": {"verifier-1"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body TokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.AccessToken != "access-1" || body.RefreshToken != "refresh-1" || body.IDToken == "" {
			t.Fatalf("body = %+v", body)
		}
	})

	t.Run("invalid ID token", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"bad-id-token"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "ID token verification failed") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("unparseable claims", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"bad-claims"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("response without ID token", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"no-id-token"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body TokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.IDToken != "" || body.AccessToken != "access-no-id" {
			t.Fatalf("body = %+v", body)
		}
	})

	t.Run("refresh token required", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("refresh failure", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"boom"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Token refresh failed") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("refresh success", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"refresh-1"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body TokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.AccessToken != "access-1" {
			t.Fatalf("body = %+v", body)
		}
	})

	t.Run("unsupported grant", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"password"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestHandleUserInfoKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	t.Run("missing header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleUserInfo(rec, httptest.NewRequest(http.MethodGet, "/userinfo", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("bad header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Basic abc")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("rejected token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer rejected")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid upstream JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer bad-json")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("unparseable claims", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer bad-claims")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("success", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer access-1")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["sub"] != "subject-1" || body["preferred_username"] != "alice" || body["given_name"] != "Alice" {
			t.Fatalf("body = %v", body)
		}
	})
}

func TestHandleUsersKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	t.Run("missing bearer token", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleUsers(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("upstream error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/users", nil)
		req.Header.Set("Authorization", "Bearer admin-rejected")
		rec := httptest.NewRecorder()
		handleUsers(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid upstream JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/users", nil)
		req.Header.Set("Authorization", "Bearer admin-badjson")
		rec := httptest.NewRecorder()
		handleUsers(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("success", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/users", nil)
		req.Header.Set("Authorization", "Bearer admin-ok")
		rec := httptest.NewRecorder()
		handleUsers(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []map[string]any `json:"items"`
			Total int              `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Total != 2 || len(body.Items) != 2 {
			t.Fatalf("body = %+v", body)
		}
	})

	t.Run("transport error", func(t *testing.T) {
		_keycloakURL = closedKeycloakEndpoint(t)
		req := httptest.NewRequest(http.MethodGet, "/users", nil)
		req.Header.Set("Authorization", "Bearer admin-ok")
		rec := httptest.NewRecorder()
		handleUsers(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestHandleGroupsKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	t.Run("missing bearer token", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleGroups(rec, httptest.NewRequest(http.MethodGet, "/groups", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("upstream error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/groups", nil)
		req.Header.Set("Authorization", "Bearer admin-rejected")
		rec := httptest.NewRecorder()
		handleGroups(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid upstream JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/groups", nil)
		req.Header.Set("Authorization", "Bearer admin-badjson")
		rec := httptest.NewRecorder()
		handleGroups(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("success", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/groups", nil)
		req.Header.Set("Authorization", "Bearer admin-ok")
		rec := httptest.NewRecorder()
		handleGroups(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []map[string]any `json:"items"`
			Total int              `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Total != 1 || body.Items[0]["name"] != "admins" {
			t.Fatalf("body = %+v", body)
		}
	})

	t.Run("transport error", func(t *testing.T) {
		_keycloakURL = closedKeycloakEndpoint(t)
		req := httptest.NewRequest(http.MethodGet, "/groups", nil)
		req.Header.Set("Authorization", "Bearer admin-ok")
		rec := httptest.NewRecorder()
		handleGroups(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestHandleHealthKeycloak(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	rec := httptest.NewRecorder()
	handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "healthy" || body["url"] != f.srv.URL || body["realm"] != "test" {
		t.Fatalf("body = %v", body)
	}
}

func TestGetAdminToken(t *testing.T) {
	f := newFakeKeycloak(t)
	configureKeycloak(t, f)

	if got := getAdminToken(); got != "admin-token" {
		t.Fatalf("token = %q", got)
	}
	if got := getAdminToken(); got != "admin-token" {
		t.Fatalf("cached token = %q", got)
	}

	_adminToken = ""
	_adminExpiry = time.Time{}
	_keycloakURL = closedKeycloakEndpoint(t)
	if got := getAdminToken(); got != "" {
		t.Fatalf("token from unreachable endpoint = %q", got)
	}

	_adminToken = ""
	_adminExpiry = time.Time{}
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{"))
	}))
	defer badJSON.Close()
	_keycloakURL = badJSON.URL
	if got := getAdminToken(); got != "" {
		t.Fatalf("token from invalid JSON = %q", got)
	}
}

func TestIsAllowedRedirectKeycloak(t *testing.T) {
	prev := _redirectURL
	t.Cleanup(func() { _redirectURL = prev })
	_redirectURL = " https://app.example/cb , https://alt.example/cb"

	if !isAllowedRedirect("https://app.example/cb") || !isAllowedRedirect("https://alt.example/cb") {
		t.Fatal("allowlisted redirect rejected")
	}
	if isAllowedRedirect("https://evil.example/cb") || isAllowedRedirect("") {
		t.Fatal("unexpected redirect accepted")
	}

	_redirectURL = ""
	if isAllowedRedirect("https://app.example/cb") {
		t.Fatal("redirect accepted without allowlist")
	}
}

func TestAuthenticateClientKeycloak(t *testing.T) {
	prevID, prevSecret := _clientID, _clientSecret
	t.Cleanup(func() {
		_clientID, _clientSecret = prevID, prevSecret
	})
	_clientID = "client-1"
	_clientSecret = "secret-1"

	parse := func(values url.Values) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := req.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		return req
	}

	if !authenticateClient(parse(url.Values{"client_id": {"client-1"}, "client_secret": {"secret-1"}})) {
		t.Fatal("valid form credentials rejected")
	}
	if authenticateClient(parse(url.Values{"client_id": {"client-1"}, "client_secret": {"wrong"}})) {
		t.Fatal("wrong secret accepted")
	}
	if authenticateClient(parse(url.Values{"client_id": {"other"}, "client_secret": {"secret-1"}})) {
		t.Fatal("wrong client accepted")
	}

	basic := httptest.NewRequest(http.MethodPost, "/token", nil)
	basic.SetBasicAuth("client-1", "secret-1")
	if err := basic.ParseForm(); err != nil {
		t.Fatalf("parse form: %v", err)
	}
	if !authenticateClient(basic) {
		t.Fatal("valid basic credentials rejected")
	}

	_clientSecret = ""
	if authenticateClient(parse(url.Values{"client_id": {"client-1"}, "client_secret": {""}})) != true {
		t.Fatal("public client without secret rejected")
	}
	if authenticateClient(parse(url.Values{"client_id": {"client-1"}, "client_secret": {"unexpected"}})) {
		t.Fatal("public client with secret accepted")
	}
}

func TestCopyBearerToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/users", nil)
	target := httptest.NewRequest(http.MethodGet, "/admin", nil)

	rec := httptest.NewRecorder()
	if copyBearerToken(rec, req, target) {
		t.Fatal("missing bearer token accepted")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}

	req.Header.Set("Authorization", "Bearer token-1")
	rec = httptest.NewRecorder()
	if !copyBearerToken(rec, req, target) {
		t.Fatalf("bearer token rejected: %d", rec.Code)
	}
	if target.Header.Get("Authorization") != "Bearer token-1" {
		t.Fatalf("authorization = %q", target.Header.Get("Authorization"))
	}

	req.Header.Set("Authorization", "bearer token-2")
	rec = httptest.NewRecorder()
	if !copyBearerToken(rec, req, target) {
		t.Fatalf("lowercase bearer rejected: %d", rec.Code)
	}

	req.Header.Set("Authorization", "Bearer   ")
	rec = httptest.NewRecorder()
	if copyBearerToken(rec, req, target) {
		t.Fatal("empty bearer token accepted")
	}
}

func TestGetEnvOrKeycloak(t *testing.T) {
	t.Setenv("ORION_TEST_KC_ENV", "")
	if got := getEnvOr("ORION_TEST_KC_ENV", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("ORION_TEST_KC_ENV", "value")
	if got := getEnvOr("ORION_TEST_KC_ENV", "fallback"); got != "value" {
		t.Fatalf("got %q", got)
	}
}
