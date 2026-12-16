package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/confidential"
)

func saveAzureGlobals(t *testing.T) {
	t.Helper()
	clientID, clientSecret, tenantID, redirectURL := _clientID, _clientSecret, _tenantID, _redirectURL
	loginBase, graphURL := _loginBaseURL, _graphUserInfoURL
	msalClient := _msalClient
	t.Cleanup(func() {
		_clientID, _clientSecret, _tenantID, _redirectURL = clientID, clientSecret, tenantID, redirectURL
		_loginBaseURL, _graphUserInfoURL = loginBase, graphURL
		_msalClient = msalClient
	})
}

func configureAzure() {
	_clientID = "client-1"
	_clientSecret = "secret-1"
	_tenantID = "tenant-1"
	_redirectURL = "https://app.example/cb"
}

func closedEndpoint(t *testing.T) string {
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

func TestHandleOIDCDiscovery(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()

	rec := httptest.NewRecorder()
	handleOIDCDiscovery(rec, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if body["issuer"] != "https://login.microsoftonline.com/tenant-1/v2.0" {
		t.Fatalf("issuer = %v", body["issuer"])
	}
	if body["token_endpoint"] != "https://login.microsoftonline.com/tenant-1/oauth2/v2.0/token" {
		t.Fatalf("token_endpoint = %v", body["token_endpoint"])
	}
	scopes, ok := body["scopes_supported"].([]any)
	if !ok || len(scopes) != 4 {
		t.Fatalf("scopes_supported = %v", body["scopes_supported"])
	}
}

func TestHandleJWKS(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tenant-1/discovery/v2.0/keys" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("fail") == "1" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"keys":[{"kid":"key-1"}]}`))
	}))
	defer upstream.Close()

	t.Run("success", func(t *testing.T) {
		_loginBaseURL = upstream.URL
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if got := rec.Body.String(); got != `{"keys":[{"kid":"key-1"}]}` {
			t.Fatalf("body = %q", got)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("content-type = %q", got)
		}
	})

	t.Run("upstream error", func(t *testing.T) {
		_loginBaseURL = upstream.URL + "?fail=1"
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadGateway)
		}
	})

	t.Run("transport error", func(t *testing.T) {
		_loginBaseURL = closedEndpoint(t)
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
		}
		if !strings.Contains(rec.Body.String(), "Failed to fetch JWKS") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("invalid upstream URL", func(t *testing.T) {
		_loginBaseURL = "://bad"
		rec := httptest.NewRecorder()
		handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
		}
		if !strings.Contains(rec.Body.String(), "Failed to create JWKS request") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})
}

func TestHandleAuthorize(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()
	_redirectURL = "https://app.example/cb, https://alt.example/cb"

	cases := []struct {
		name     string
		query    url.Values
		wantCode int
	}{
		{
			name:     "missing client and redirect",
			query:    url.Values{},
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "client mismatch",
			query:    url.Values{"client_id": {"other"}, "redirect_uri": {"https://app.example/cb"}, "response_type": {"code"}},
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "redirect not allowed",
			query:    url.Values{"client_id": {"client-1"}, "redirect_uri": {"https://evil.example/cb"}, "response_type": {"code"}},
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "unsupported response type",
			query:    url.Values{"client_id": {"client-1"}, "redirect_uri": {"https://app.example/cb"}, "response_type": {"token"}},
			wantCode: http.StatusBadRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handleAuthorize(rec, httptest.NewRequest(http.MethodGet, "/authorize?"+tc.query.Encode(), nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d body=%q", rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}

	t.Run("redirects with optional params", func(t *testing.T) {
		query := url.Values{
			"client_id":             {"client-1"},
			"redirect_uri":          {"https://alt.example/cb"},
			"response_type":         {"code"},
			"state":                 {"state-1"},
			"scope":                 {"openid profile"},
			"prompt":                {"consent"},
			"nonce":                 {"nonce-1"},
			"code_challenge":        {"challenge-1"},
			"code_challenge_method": {"S256"},
		}
		rec := httptest.NewRecorder()
		handleAuthorize(rec, httptest.NewRequest(http.MethodGet, "/authorize?"+query.Encode(), nil))

		if rec.Code != http.StatusFound {
			t.Fatalf("status = %d, want %d body=%q", rec.Code, http.StatusFound, rec.Body.String())
		}
		location, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse location: %v", err)
		}
		if location.Host != "login.microsoftonline.com" || location.Path != "/tenant-1/oauth2/v2.0/authorize" {
			t.Fatalf("location = %s", location)
		}
		got := location.Query()
		for key, want := range map[string]string{
			"client_id":             "client-1",
			"redirect_uri":          "https://alt.example/cb",
			"response_type":         "code",
			"state":                 "state-1",
			"scope":                 "openid profile",
			"prompt":                "consent",
			"nonce":                 "nonce-1",
			"code_challenge":        "challenge-1",
			"code_challenge_method": "S256",
			"response_mode":         "query",
		} {
			if got.Get(key) != want {
				t.Fatalf("%s = %q, want %q", key, got.Get(key), want)
			}
		}
	})
}

func newAzureTokenEndpoint(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tenant-1/oauth2/v2.0/token" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Form.Get("code") {
		case "boom":
			w.WriteHeader(http.StatusInternalServerError)
			return
		case "badjson":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
			return
		}
		if r.Form.Get("refresh_token") == "boom" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.Form.Get("refresh_token") == "badjson" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "access-1",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "refresh-1",
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHandleToken(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()
	upstream := newAzureTokenEndpoint(t)
	_loginBaseURL = upstream.URL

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
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
	})

	t.Run("wrong basic credentials", func(t *testing.T) {
		req := form(url.Values{"grant_type": {"authorization_code"}})
		req.SetBasicAuth("client-1", "wrong")
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("unsupported grant with form credentials", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleToken(rec, form(url.Values{
			"grant_type":    {"password"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("authorization code with disallowed redirect", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"redirect_uri":  {"https://evil.example/cb"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("authorization code exchange succeeds", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"code-1"},
			"redirect_uri":  {"https://app.example/cb"},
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
		if body.AccessToken != "access-1" || body.TokenType != "Bearer" || body.ExpiresIn != 3600 {
			t.Fatalf("token response = %+v", body)
		}
	})

	t.Run("authorization code exchange upstream failure", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"boom"},
			"redirect_uri":  {"https://app.example/cb"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "token exchange failed") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("authorization code exchange invalid JSON", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"badjson"},
			"redirect_uri":  {"https://app.example/cb"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("refresh succeeds", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"refresh-1"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		req.SetBasicAuth("client-1", "secret-1")
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body TokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.RefreshToken != "refresh-1" {
			t.Fatalf("refresh token = %q", body.RefreshToken)
		}
	})

	t.Run("refresh upstream failure", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"boom"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "refresh failed") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("refresh invalid JSON", func(t *testing.T) {
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"badjson"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("authorization code exchange endpoint unreachable", func(t *testing.T) {
		_loginBaseURL = closedEndpoint(t)
		req := form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"code-1"},
			"redirect_uri":  {"https://app.example/cb"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
		_loginBaseURL = upstream.URL
	})

	t.Run("token endpoint unreachable", func(t *testing.T) {
		_loginBaseURL = closedEndpoint(t)
		req := form(url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"refresh-1"},
			"client_id":     {"client-1"},
			"client_secret": {"secret-1"},
		})
		rec := httptest.NewRecorder()
		handleToken(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func newAzureUserInfoEndpoint(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oidc/userinfo" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") {
		case "full-token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":    "sub-1",
				"oid":    "oid-1",
				"name":   "Alice",
				"email":  "alice@example.com",
				"tid":    "tenant-1",
				"groups": []string{"admins"},
				"roles":  []string{"reader"},
			})
		case "sub-only":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub": "sub-9",
				"tid": "tenant-9",
			})
		case "badjson":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHandleUserInfo(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()
	upstream := newAzureUserInfoEndpoint(t)
	_graphUserInfoURL = upstream.URL + "/oidc/userinfo"

	t.Run("missing header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handleUserInfo(rec, httptest.NewRequest(http.MethodGet, "/userinfo", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("bad header format", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Token abc")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid access token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer rejected")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("upstream returns invalid JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer badjson")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("upstream unreachable", func(t *testing.T) {
		_graphUserInfoURL = closedEndpoint(t) + "/oidc/userinfo"
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer full-token")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("upstream URL invalid", func(t *testing.T) {
		_graphUserInfoURL = "://bad"
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer full-token")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("success returns claims and caches user", func(t *testing.T) {
		_graphUserInfoURL = upstream.URL + "/oidc/userinfo"
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer full-token")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["sub"] != "oid-1" || body["email"] != "alice@example.com" || body["tid"] != "tenant-1" {
			t.Fatalf("body = %v", body)
		}
		if _, ok := _userCache.Load("oid-1"); !ok {
			t.Fatal("user was not cached by oid")
		}
	})

	t.Run("success falls back to sub and derived email", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/userinfo", nil)
		req.Header.Set("Authorization", "Bearer sub-only")
		rec := httptest.NewRecorder()
		handleUserInfo(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["sub"] != "sub-9" {
			t.Fatalf("sub = %v", body["sub"])
		}
		// The derived email is built from the raw oid claim, which is empty here.
		if body["email"] != "@tenant-9.onmicrosoft.com" {
			t.Fatalf("email = %v", body["email"])
		}
	})
}

func TestHandleHealth(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()
	_msalClient = nil

	rec := httptest.NewRecorder()
	handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "degraded" {
		t.Fatalf("status = %v", body["status"])
	}
	if body["tenant_id"] != "tenant-1" || body["client_id"] != "client-1" {
		t.Fatalf("body = %v", body)
	}

	_msalClient = &confidential.Client{}
	rec = httptest.NewRecorder()
	handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "healthy" {
		t.Fatalf("status = %v", body["status"])
	}
}

func TestInitializeMSAL(t *testing.T) {
	saveAzureGlobals(t)

	_clientID, _clientSecret, _tenantID = "", "", ""
	err := initializeMSAL()
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err = %v", err)
	}

	_clientID, _clientSecret, _tenantID = "client-1", "secret-1", "tenant-1"
	_msalClient = nil
	if err := initializeMSAL(); err != nil {
		t.Fatalf("initializeMSAL: %v", err)
	}
	if _msalClient == nil {
		t.Fatal("msal client not set")
	}

	authority := _authority
	_authority = "://bad"
	_msalClient = nil
	if err := initializeMSAL(); err == nil {
		t.Fatal("expected error for malformed authority")
	}
	_authority = authority
}

func TestAuthenticateClient(t *testing.T) {
	saveAzureGlobals(t)
	configureAzure()

	newFormRequest := func(values url.Values) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := req.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		return req
	}

	if !authenticateClient(newFormRequest(url.Values{"client_id": {"client-1"}, "client_secret": {"secret-1"}})) {
		t.Fatal("form credentials rejected")
	}
	if authenticateClient(newFormRequest(url.Values{"client_id": {"client-1"}, "client_secret": {"wrong"}})) {
		t.Fatal("wrong form secret accepted")
	}
	if authenticateClient(newFormRequest(url.Values{"client_id": {"other"}, "client_secret": {"secret-1"}})) {
		t.Fatal("wrong form client accepted")
	}

	basic := httptest.NewRequest(http.MethodPost, "/token", nil)
	basic.SetBasicAuth("client-1", "secret-1")
	if err := basic.ParseForm(); err != nil {
		t.Fatalf("parse form: %v", err)
	}
	if !authenticateClient(basic) {
		t.Fatal("basic credentials rejected")
	}

	empty := httptest.NewRequest(http.MethodPost, "/token", nil)
	if err := empty.ParseForm(); err != nil {
		t.Fatalf("parse form: %v", err)
	}
	if authenticateClient(empty) {
		t.Fatal("empty credentials accepted")
	}
}

func TestIsAllowedRedirect(t *testing.T) {
	saveAzureGlobals(t)
	_redirectURL = " https://app.example/cb , https://alt.example/cb"

	if isAllowedRedirect("https://app.example/cb") != true {
		t.Fatal("first allowlisted redirect rejected")
	}
	if isAllowedRedirect("https://alt.example/cb") != true {
		t.Fatal("trimmed allowlisted redirect rejected")
	}
	if isAllowedRedirect("https://evil.example/cb") {
		t.Fatal("unknown redirect accepted")
	}
	if isAllowedRedirect("") {
		t.Fatal("empty redirect accepted")
	}

	_redirectURL = ""
	if isAllowedRedirect("https://app.example/cb") {
		t.Fatal("redirect accepted without allowlist")
	}
}

func TestGetEnvOr(t *testing.T) {
	t.Setenv("ORION_TEST_ENV", "")
	if got := getEnvOr("ORION_TEST_ENV", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("ORION_TEST_ENV", "value")
	if got := getEnvOr("ORION_TEST_ENV", "fallback"); got != "value" {
		t.Fatalf("got %q", got)
	}
}

func TestURLEncode(t *testing.T) {
	if got := urlEncode("a b&c/d"); got != "a+b%26c%2Fd" {
		t.Fatalf("got %q", got)
	}
}
