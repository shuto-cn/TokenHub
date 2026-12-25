package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOIDCIdentityProviderIssuerDiscoveryLogin(t *testing.T) {
	var issuer string
	discoveryRequests := 0
	var tokenRequested bool
	var userInfoRequested bool
	providerAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			discoveryRequests++
			writeJSON(w, http.StatusOK, map[string]any{
				"issuer":                 issuer,
				"authorization_endpoint": issuer + "/authorize",
				"token_endpoint":         issuer + "/token",
				"userinfo_endpoint":      issuer + "/userinfo",
			})
		case "/token":
			tokenRequested = true
			if r.Method != http.MethodPost || r.Header.Get("content-type") != "application/x-www-form-urlencoded" {
				t.Fatalf("unexpected token request: method=%s content-type=%s", r.Method, r.Header.Get("content-type"))
			}
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "oidc-code" ||
				r.Form.Get("client_id") != "oidc-client" || r.Form.Get("client_secret") != "oidc-secret" ||
				r.Form.Get("redirect_uri") != "http://localhost:8080/api/admin/auth/oauth/callback" ||
				r.Form.Get("code_verifier") == "" {
				t.Fatalf("unexpected token form: %v", r.Form)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": "oidc-access-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		case "/userinfo":
			userInfoRequested = true
			if r.Header.Get("authorization") != "Bearer oidc-access-token" {
				t.Fatalf("unexpected userinfo authorization: %s", r.Header.Get("authorization"))
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"sub":                "oidc-subject",
				"preferred_username": "oidc-user",
				"name":               "OIDC User",
				"email":              "oidc-user@example.test",
				"email_verified":     true,
			})
		default:
			t.Fatalf("unexpected provider API path: %s", r.URL.Path)
		}
	}))
	defer providerAPI.Close()
	issuer = providerAPI.URL

	store := NewMemoryStore()
	server := NewWithConfig(store, Config{AdminToken: "oidc-admin", SecretKey: "oidc-secret-key"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()
	created := doJSON(t, app, http.MethodPost, "/api/admin/resources/identity-providers", map[string]any{
		"name":   "Discovered OIDC",
		"status": StatusActive,
		"fields": map[string]any{
			"provider_type":  "oidc",
			"issuer_url":     issuer,
			"client_id":      "oidc-client",
			"client_secret":  "oidc-secret",
			"scopes":         "openid profile email",
			"username_claim": "preferred_username",
			"email_claim":    "email",
			"subject_claim":  "sub",
		},
	}, "oidc-admin")
	if created.Code != http.StatusCreated {
		t.Fatalf("create issuer-only OIDC provider = %d: %s", created.Code, created.Body)
	}
	providerID := responseResourceID(t, created.Body)

	startRequest := httptest.NewRequest(http.MethodGet,
		adminOAuthStartURLForTest(t, "http://localhost:8080/api/admin/auth/oauth/start?id="+providerID+"&return_url="+url.QueryEscape("http://localhost:3000/overview")), nil)
	startRequest.Host = "localhost:8080"
	startResponse := httptest.NewRecorder()
	app.ServeHTTP(startResponse, startRequest)
	if startResponse.Code != http.StatusFound {
		t.Fatalf("OIDC start failed: status=%d body=%s", startResponse.Code, startResponse.Body.String())
	}
	authorizeTarget, err := url.Parse(startResponse.Header().Get("location"))
	if err != nil {
		t.Fatal(err)
	}
	if authorizeTarget.Scheme+"://"+authorizeTarget.Host+authorizeTarget.Path != issuer+"/authorize" ||
		authorizeTarget.Query().Get("client_id") != "oidc-client" ||
		authorizeTarget.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected discovery authorize target: %s", authorizeTarget.String())
	}

	callbackRequest := httptest.NewRequest(http.MethodGet,
		"http://localhost:8080/api/admin/auth/oauth/callback?code=oidc-code&state="+url.QueryEscape(authorizeTarget.Query().Get("state")), nil)
	callbackRequest.Host = "localhost:8080"
	callbackRequest.AddCookie(requireResponseCookieWithPrefix(t, startResponse, adminOAuthStateCookiePrefix))
	callbackResponse := httptest.NewRecorder()
	app.ServeHTTP(callbackResponse, callbackRequest)
	if callbackResponse.Code != http.StatusFound {
		t.Fatalf("OIDC callback failed: status=%d body=%s", callbackResponse.Code, callbackResponse.Body.String())
	}
	callbackTarget, err := url.Parse(callbackResponse.Header().Get("location"))
	if err != nil {
		t.Fatal(err)
	}
	callbackFragment, err := url.ParseQuery(callbackTarget.Fragment)
	if err != nil || callbackFragment.Get("oauth_code") == "" {
		t.Fatalf("OIDC callback did not return an exchange code: %s", callbackTarget.String())
	}
	if !tokenRequested || !userInfoRequested || discoveryRequests < 2 {
		t.Fatalf("expected discovery/token/userinfo requests, discovery=%d token=%v userinfo=%v",
			discoveryRequests, tokenRequested, userInfoRequested)
	}
	var createdUser AdminUser
	for _, candidate := range store.ListAdminUsers() {
		if candidate.Email == "oidc-user@example.test" {
			createdUser = candidate
			break
		}
	}
	if createdUser.ID == "" || createdUser.Username != "oidc-user" || createdUser.Name != "OIDC User" {
		t.Fatalf("unexpected OIDC user: %+v", createdUser)
	}
}

func TestResolveIdentityProviderEndpointsKeepsExplicitOverrides(t *testing.T) {
	var issuer string
	providerAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			t.Fatalf("unexpected discovery path: %s", r.URL.Path)
		}
		var document oidcDiscoveryDocument
		document.Issuer = issuer
		document.AuthorizationEndpoint = issuer + "/discovered-authorize"
		document.TokenEndpoint = issuer + "/discovered-token"
		document.UserinfoEndpoint = issuer + "/discovered-userinfo"
		if err := json.NewEncoder(w).Encode(document); err != nil {
			t.Fatal(err)
		}
	}))
	defer providerAPI.Close()
	issuer = providerAPI.URL

	provider := AdminResource{Fields: map[string]any{
		"provider_type": "oidc",
		"issuer_url":    issuer,
		"client_id":     "oidc-client",
		"authorize_url": "https://explicit.example.test/authorize",
	}}
	resolved, err := resolveIdentityProviderEndpoints(t.Context(), provider)
	if err != nil {
		t.Fatal(err)
	}
	if stringField(resolved.Fields, "authorize_url") != "https://explicit.example.test/authorize" ||
		stringField(resolved.Fields, "token_url") != issuer+"/discovered-token" ||
		stringField(resolved.Fields, "userinfo_url") != issuer+"/discovered-userinfo" {
		t.Fatalf("unexpected resolved endpoints: %+v", resolved.Fields)
	}
}

func TestOIDCIdentityProviderDiscoveryRejectsIssuerMismatch(t *testing.T) {
	var issuer string
	providerAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                 "https://other-issuer.example.test",
			"authorization_endpoint": issuer + "/authorize",
			"token_endpoint":         issuer + "/token",
			"userinfo_endpoint":      issuer + "/userinfo",
		})
	}))
	defer providerAPI.Close()
	issuer = providerAPI.URL

	provider := AdminResource{Fields: map[string]any{
		"provider_type": "oidc",
		"issuer_url":    issuer,
		"client_id":     "oidc-client",
	}}
	_, err := resolveIdentityProviderEndpoints(t.Context(), provider)
	if err == nil {
		t.Fatal("expected issuer mismatch to fail discovery")
	}
	httpErr := AsHTTPError(err)
	if httpErr.Status != http.StatusBadGateway || httpErr.Code != "identity_provider_discovery_failed" ||
		!strings.Contains(httpErr.Message, "issuer") {
		t.Fatalf("unexpected issuer mismatch error: %+v", httpErr)
	}
}
