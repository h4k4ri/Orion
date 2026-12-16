package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type testProvider struct {
	server         *httptest.Server
	key            *rsa.PrivateKey
	clientID       string
	tokenFails     bool
	userInfoClaims map[string]interface{}
}

func newTestProvider(t *testing.T) *testProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	provider := &testProvider{
		key:      key,
		clientID: "orion-client",
		userInfoClaims: map[string]interface{}{
			"sub":    "user-1",
			"email":  "alice@example.com",
			"name":   "Alice",
			"groups": []string{"ops", "dev"},
		},
	}

	var server *httptest.Server
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, value interface{}) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]interface{}{
			"issuer":                                server.URL,
			"authorization_endpoint":                server.URL + "/auth",
			"token_endpoint":                        server.URL + "/token",
			"jwks_uri":                              server.URL + "/keys",
			"userinfo_endpoint":                     server.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]interface{}{
			"keys": []map[string]interface{}{{
				"kty": "RSA",
				"kid": "test-key",
				"use": "sig",
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if provider.tokenFails {
			http.Error(w, "invalid grant", http.StatusBadRequest)
			return
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("code") != "valid-code" {
			http.Error(w, "invalid code", http.StatusBadRequest)
			return
		}
		idToken := provider.signToken(t, map[string]interface{}{
			"iss":    server.URL,
			"aud":    provider.clientID,
			"sub":    "user-1",
			"exp":    time.Now().Add(time.Hour).Unix(),
			"iat":    time.Now().Add(-time.Minute).Unix(),
			"email":  "alice@example.com",
			"name":   "Alice",
			"groups": []string{"ops", "dev"},
		})
		writeJSON(w, map[string]interface{}{
			"access_token":  "access-token",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "refresh-token",
			"id_token":      idToken,
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		writeJSON(w, provider.userInfoClaims)
	})

	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	provider.server = server
	return provider
}

func (p *testProvider) signToken(t *testing.T, claims map[string]interface{}) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"test-key","typ":"JWT"}`))
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (p *testProvider) verifier(t *testing.T, scopes []string) *OIDCVerifier {
	t.Helper()
	verifier, err := NewOIDCVerifier(context.Background(), OIDCConfig{
		IssuerURL:    p.server.URL,
		ClientID:     p.clientID,
		ClientSecret: "secret",
		RedirectURL:  "http://localhost/callback",
		Scopes:       scopes,
	})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	return verifier
}

func TestNewOIDCVerifierDefaults(t *testing.T) {
	provider := newTestProvider(t)
	verifier := provider.verifier(t, nil)

	authURL, err := url.Parse(verifier.AuthCodeURL("state-1"))
	if err != nil {
		t.Fatalf("parse auth URL: %v", err)
	}
	query := authURL.Query()
	if query.Get("client_id") != provider.clientID || query.Get("state") != "state-1" {
		t.Fatalf("unexpected auth URL query %v", query)
	}
	if scope := query.Get("scope"); scope != "openid profile email" {
		t.Fatalf("unexpected default scopes %q", scope)
	}
}

func TestNewOIDCVerifierCustomScopes(t *testing.T) {
	provider := newTestProvider(t)
	verifier := provider.verifier(t, []string{"openid", "groups"})

	authURL, err := url.Parse(verifier.AuthCodeURL("state-2"))
	if err != nil {
		t.Fatalf("parse auth URL: %v", err)
	}
	if scope := authURL.Query().Get("scope"); scope != "openid groups" {
		t.Fatalf("unexpected custom scopes %q", scope)
	}
}

func TestNewOIDCVerifierFailsForUnreachableIssuer(t *testing.T) {
	_, err := NewOIDCVerifier(context.Background(), OIDCConfig{IssuerURL: "http://127.0.0.1:1", ClientID: "client"})
	if err == nil {
		t.Fatal("expected provider discovery error")
	}
}

func TestDiscoverOIDCConfiguration(t *testing.T) {
	provider := newTestProvider(t)
	verifier := provider.verifier(t, nil)

	config, err := verifier.DiscoverOIDCConfiguration(context.Background())
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if config.Issuer != provider.server.URL {
		t.Fatalf("unexpected issuer %q", config.Issuer)
	}
	if config.AuthorizationEndpoint != provider.server.URL+"/auth" || config.TokenEndpoint != provider.server.URL+"/token" {
		t.Fatalf("unexpected endpoints %+v", config)
	}
	if config.JWKSURI != "" {
		t.Fatalf("expected conservative empty JWKS URI, got %q", config.JWKSURI)
	}

	if _, err := (&OIDCVerifier{}).DiscoverOIDCConfiguration(context.Background()); err == nil {
		t.Fatal("expected error for uninitialized provider")
	}
}

func TestExchange(t *testing.T) {
	provider := newTestProvider(t)
	verifier := provider.verifier(t, nil)

	token, err := verifier.Exchange(context.Background(), "valid-code")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if token.AccessToken != "access-token" || token.RefreshToken != "refresh-token" {
		t.Fatalf("unexpected token %+v", token)
	}

	provider.tokenFails = true
	if _, err := verifier.Exchange(context.Background(), "valid-code"); err == nil {
		t.Fatal("expected exchange failure")
	}
}

func TestVerifyIDToken(t *testing.T) {
	provider := newTestProvider(t)
	verifier := provider.verifier(t, nil)

	token, err := verifier.Exchange(context.Background(), "valid-code")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	user, err := verifier.VerifyIDToken(context.Background(), token.Extra("id_token").(string))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if user.Subject != "user-1" || user.Email != "alice@example.com" || user.Name != "Alice" {
		t.Fatalf("unexpected user %+v", user)
	}
	if len(user.Groups) != 2 || user.Groups[0] != "ops" {
		t.Fatalf("unexpected groups %+v", user.Groups)
	}

	if _, err := verifier.VerifyIDToken(context.Background(), "not-a-token"); err == nil {
		t.Fatal("expected malformed token error")
	}

	expired := provider.signToken(t, map[string]interface{}{
		"iss": provider.server.URL, "aud": provider.clientID, "sub": "user-1",
		"exp": time.Now().Add(-time.Hour).Unix(), "iat": time.Now().Add(-2 * time.Hour).Unix(),
	})
	if _, err := verifier.VerifyIDToken(context.Background(), expired); err == nil {
		t.Fatal("expected expired token error")
	}

	wrongAudience := provider.signToken(t, map[string]interface{}{
		"iss": provider.server.URL, "aud": "other-client", "sub": "user-1",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	if _, err := verifier.VerifyIDToken(context.Background(), wrongAudience); err == nil {
		t.Fatal("expected audience error")
	}

	invalidClaims := provider.signToken(t, map[string]interface{}{
		"iss": provider.server.URL, "aud": provider.clientID, "sub": "user-1",
		"exp": time.Now().Add(time.Hour).Unix(), "groups": "not-a-list",
	})
	if _, err := verifier.VerifyIDToken(context.Background(), invalidClaims); err == nil {
		t.Fatal("expected claims parsing error")
	}
}

func TestGetUserInfo(t *testing.T) {
	provider := newTestProvider(t)
	verifier := provider.verifier(t, nil)

	user, err := verifier.GetUserInfo(context.Background(), &oauth2.Token{AccessToken: "access-token"})
	if err != nil {
		t.Fatalf("user info: %v", err)
	}
	if user.Subject != "user-1" || user.Email != "alice@example.com" || user.Name != "Alice" {
		t.Fatalf("unexpected user %+v", user)
	}
	if len(user.Groups) != 2 {
		t.Fatalf("unexpected groups %+v", user.Groups)
	}

	if _, err := verifier.GetUserInfo(context.Background(), &oauth2.Token{AccessToken: "bad-token"}); err == nil {
		t.Fatal("expected user info request error")
	}

	provider.userInfoClaims = map[string]interface{}{"sub": "user-1", "groups": "not-a-list"}
	if _, err := verifier.GetUserInfo(context.Background(), &oauth2.Token{AccessToken: "access-token"}); err == nil {
		t.Fatal("expected user info claims parsing error")
	}
}

func TestParseRolesFromClaims(t *testing.T) {
	claims := &Claims{Groups: []string{"group-a"}, Roles: []string{"role-a"}}

	if got := ParseRolesFromClaims(claims, ""); len(got) != 1 || got[0] != "role-a" {
		t.Fatalf("unexpected default roles %v", got)
	}
	if got := ParseRolesFromClaims(claims, "roles"); len(got) != 1 || got[0] != "role-a" {
		t.Fatalf("unexpected roles %v", got)
	}
	if got := ParseRolesFromClaims(claims, "groups"); len(got) != 1 || got[0] != "group-a" {
		t.Fatalf("unexpected groups %v", got)
	}
	if got := ParseRolesFromClaims(claims, "custom"); len(got) != 2 || got[0] != "role-a" || got[1] != "group-a" {
		t.Fatalf("unexpected merged roles %v", got)
	}
}

func TestMapExternalUserToLocal(t *testing.T) {
	user := MapExternalUserToLocal(&UserInfo{
		Subject: "user-1",
		Email:   "alice@example.com",
		Name:    "Alice",
		Groups:  []string{"ops"},
	}, "tenant-1")
	if user.ExternalID != "user-1" || user.TenantID != "tenant-1" || user.Username != "Alice" || user.Email != "alice@example.com" {
		t.Fatalf("unexpected local user %+v", user)
	}
	if len(user.Groups) != 1 || user.Groups[0] != "ops" {
		t.Fatalf("unexpected groups %+v", user.Groups)
	}

	withoutName := MapExternalUserToLocal(&UserInfo{Subject: "user-2", Email: "bob@example.com"}, "tenant-1")
	if withoutName.Username != "bob@example.com" {
		t.Fatalf("expected email fallback username, got %q", withoutName.Username)
	}

	empty := MapExternalUserToLocal(&UserInfo{}, "tenant-1")
	if empty.Username != "" || empty.Email != "" {
		t.Fatalf("unexpected empty user %+v", empty)
	}
}
