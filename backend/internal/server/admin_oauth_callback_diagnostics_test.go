package server

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func completeOAuth2ProviderFields() map[string]any {
	return map[string]any{
		"provider_type": "oauth2",
		"client_id":     "client",
		"authorize_url": "https://idp.example.test/authorize",
		"token_url":     "https://idp.example.test/token",
		"userinfo_url":  "https://idp.example.test/userinfo",
	}
}

func TestIdentityProviderMutationsRejectIncompleteActiveConfiguration(t *testing.T) {
	store := NewMemoryStore()
	server := NewWithConfig(store, Config{AdminToken: "identity-admin", SecretKey: "identity-secret-key"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	missing := doJSON(t, app, http.MethodPost, "/api/admin/resources/identity-providers", map[string]any{
		"name":   "Incomplete OIDC",
		"status": StatusActive,
		"fields": map[string]any{"provider_type": "oidc", "client_id": "client"},
	}, "identity-admin")
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body, "identity_provider_incomplete") ||
		!strings.Contains(missing.Body, "authorize_url") || !strings.Contains(missing.Body, "token_url") ||
		!strings.Contains(missing.Body, "userinfo_url") {
		t.Fatalf("incomplete active provider = %d: %s", missing.Code, missing.Body)
	}
	if resources := store.ListResources("identity-providers"); len(resources) != 0 {
		t.Fatalf("invalid provider was persisted: %+v", resources)
	}

	complete := completeOAuth2ProviderFields()
	created := doJSON(t, app, http.MethodPost, "/api/admin/resources/identity-providers", map[string]any{
		"name": "Complete OAuth2", "status": StatusActive, "fields": complete,
	}, "identity-admin")
	if created.Code != http.StatusCreated {
		t.Fatalf("complete provider = %d: %s", created.Code, created.Body)
	}
	providerID := responseResourceID(t, created.Body)

	removedTokenURL := map[string]any{}
	for key, value := range complete {
		removedTokenURL[key] = value
	}
	delete(removedTokenURL, "token_url")
	brokenPatch := doJSON(t, app, http.MethodPatch, "/api/admin/resources/identity-providers/"+providerID, map[string]any{
		"name": "Complete OAuth2", "fields": removedTokenURL,
	}, "identity-admin")
	if brokenPatch.Code != http.StatusBadRequest || !strings.Contains(brokenPatch.Body, "token_url") {
		t.Fatalf("patch removing token_url = %d: %s", brokenPatch.Code, brokenPatch.Body)
	}
	stored, err := server.findResource("identity-providers", providerID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Fields["token_url"] != complete["token_url"] {
		t.Fatalf("rejected patch changed stored fields: %+v", stored.Fields)
	}

	disabled := doJSON(t, app, http.MethodPost, "/api/admin/resources/identity-providers", map[string]any{
		"name":   "Incomplete Disabled",
		"status": StatusDisabled,
		"fields": map[string]any{"provider_type": "oidc", "client_id": "client"},
	}, "identity-admin")
	if disabled.Code != http.StatusCreated {
		t.Fatalf("disabled incomplete provider = %d: %s", disabled.Code, disabled.Body)
	}

	platform := doJSON(t, app, http.MethodPost, "/api/admin/resources/identity-providers", map[string]any{
		"name": "WeCom platform", "status": StatusActive,
		"fields": map[string]any{
			"provider_type": "oauth2", "provider_template": identityProviderWeCom,
			"client_id": "client", "authorize_url": "https://idp.example.test/authorize",
			"token_url": "https://idp.example.test/token", "userinfo_url": "https://idp.example.test/userinfo",
		},
	}, "identity-admin")
	if platform.Code != http.StatusBadRequest || !strings.Contains(platform.Body, "client_secret") ||
		!strings.Contains(platform.Body, "agent_id") {
		t.Fatalf("incomplete WeCom provider = %d: %s", platform.Code, platform.Body)
	}
}

func TestLegacyIncompleteActiveProviderIsHiddenFromLogin(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("identity-providers", AdminResource{
		ID: "idp_legacy_incomplete", Name: "Legacy Incomplete", Status: StatusActive,
		Fields: map[string]any{"provider_type": "oauth2", "client_id": "client", "authorize_url": "https://idp.example.test/authorize"},
	})
	server := NewWithConfig(store, Config{AdminToken: "identity-admin", SecretKey: "identity-secret-key"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })

	response := doJSON(t, server.Handler(), http.MethodGet, "/api/admin/auth/identity-providers", nil, "")
	if response.Code != http.StatusOK || strings.Contains(response.Body, "Legacy Incomplete") {
		t.Fatalf("legacy incomplete provider was offered for login = %d: %s", response.Code, response.Body)
	}
}

func TestAdminAuthEndpointsAreNotCacheable(t *testing.T) {
	store := NewMemoryStore()
	server := NewWithConfig(store, Config{AdminToken: "cache-admin", SecretKey: "cache-secret-key"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/admin/auth/login", `{"username":"missing","password":"wrong"}`},
		{http.MethodPost, "/api/admin/auth/logout", `{}`},
		{http.MethodGet, "/api/admin/auth/me", ""},
		{http.MethodPost, "/api/admin/auth/reset-password", `{}`},
		{http.MethodGet, "/api/admin/auth/identity-providers", ""},
		{http.MethodGet, "/api/admin/auth/oauth/start", ""},
		{http.MethodGet, "/api/admin/auth/oauth/callback", ""},
		{http.MethodPost, "/api/admin/auth/oauth/exchange", `{}`},
	}
	for _, tc := range cases {
		request := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		request.Header.Set("content-type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if cacheControl := response.Header().Get("Cache-Control"); cacheControl != "no-store" {
			t.Fatalf("%s %s Cache-Control = %q, status=%d body=%s", tc.method, tc.path, cacheControl, response.Code, response.Body.String())
		}
	}
}

func TestAdminOAuthCallbackFailureLogsDiagnosticsWithoutSecrets(t *testing.T) {
	var logs bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousOutput) })

	const accessToken = "provider-access-token-secret"
	providerAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"` + accessToken + `","token_type":"Bearer","expires_in":3600}`))
		case "/userinfo":
			_, _ = w.Write([]byte(`{"sub":"unverified-subject","preferred_username":"unverified-user","name":"Unverified User","email":"unverified-user@example.test","email_verified":false}`))
		default:
			t.Fatalf("unexpected provider API path: %s", r.URL.Path)
		}
	}))
	t.Cleanup(providerAPI.Close)

	store := NewMemoryStore()
	fields := completeOAuth2ProviderFields()
	fields["token_url"] = providerAPI.URL + "/token"
	fields["userinfo_url"] = providerAPI.URL + "/userinfo"
	store.CreateResource("identity-providers", AdminResource{
		ID: "idp_unverified", Name: "Unverified IdP", Status: StatusActive,
		Fields: fields,
	})
	server := NewWithConfig(store, Config{PublicBaseURL: "https://tokenhub.example", SecretKey: "test-secret"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	startResponse := httptest.NewRecorder()
	app.ServeHTTP(startResponse, httptest.NewRequest(http.MethodGet, adminOAuthStartURLForTest(t, "https://tokenhub.example/api/admin/auth/oauth/start?id=idp_unverified"), nil))
	if startResponse.Code != http.StatusFound {
		t.Fatalf("OAuth start failed: status=%d body=%s", startResponse.Code, startResponse.Body.String())
	}
	stateCookie := requireResponseCookieWithPrefix(t, startResponse, adminOAuthStateCookiePrefix)
	authorizeURL, err := url.Parse(startResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	callbackRequest := httptest.NewRequest(http.MethodGet, "https://tokenhub.example/api/admin/auth/oauth/callback?code=authorization-code&state="+url.QueryEscape(authorizeURL.Query().Get("state")), nil)
	callbackRequest.AddCookie(stateCookie)
	callbackResponse := httptest.NewRecorder()
	app.ServeHTTP(callbackResponse, callbackRequest)
	if callbackResponse.Code != http.StatusFound {
		t.Fatalf("OAuth callback failed: status=%d body=%s", callbackResponse.Code, callbackResponse.Body.String())
	}
	if !strings.Contains(callbackResponse.Header().Get("Location"), "oauth_error=user_sync_failed") {
		t.Fatalf("unexpected OAuth callback redirect: %s", callbackResponse.Header().Get("Location"))
	}
	wantLog := "oauth callback failed provider_id=idp_unverified stage=user_sync error_code=oauth_email_unverified status=403"
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("callback failure log missing %q: %s", wantLog, logs.String())
	}
	for _, secret := range []string{accessToken, "unverified-user@example.test", "authorization-code"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("callback log leaked %q: %s", secret, logs.String())
		}
	}
}

func TestAdminOAuthCallbackSuccessRecordsLoginAudit(t *testing.T) {
	providerAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"provider-access-token","token_type":"Bearer","expires_in":3600}`))
		case "/userinfo":
			_, _ = w.Write([]byte(`{"sub":"audit-subject","preferred_username":"audit-user","name":"Audit User","email":"audit-user@example.test","email_verified":true}`))
		default:
			t.Fatalf("unexpected provider API path: %s", r.URL.Path)
		}
	}))
	t.Cleanup(providerAPI.Close)

	store := NewMemoryStore()
	fields := completeOAuth2ProviderFields()
	fields["token_url"] = providerAPI.URL + "/token"
	fields["userinfo_url"] = providerAPI.URL + "/userinfo"
	store.CreateResource("identity-providers", AdminResource{
		ID: "idp_audit", Name: "Audited IdP", Status: StatusActive,
		Fields: fields,
	})
	server := NewWithConfig(store, Config{PublicBaseURL: "https://tokenhub.example", SecretKey: "test-secret"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	startResponse := httptest.NewRecorder()
	app.ServeHTTP(startResponse, httptest.NewRequest(http.MethodGet, adminOAuthStartURLForTest(t, "https://tokenhub.example/api/admin/auth/oauth/start?id=idp_audit"), nil))
	if startResponse.Code != http.StatusFound {
		t.Fatalf("OAuth start failed: status=%d body=%s", startResponse.Code, startResponse.Body.String())
	}
	stateCookie := requireResponseCookieWithPrefix(t, startResponse, adminOAuthStateCookiePrefix)
	authorizeURL, err := url.Parse(startResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	callbackRequest := httptest.NewRequest(http.MethodGet, "https://tokenhub.example/api/admin/auth/oauth/callback?code=authorization-code&state="+url.QueryEscape(authorizeURL.Query().Get("state")), nil)
	callbackRequest.AddCookie(stateCookie)
	callbackResponse := httptest.NewRecorder()
	app.ServeHTTP(callbackResponse, callbackRequest)
	if callbackResponse.Code != http.StatusFound {
		t.Fatalf("OAuth callback failed: status=%d body=%s", callbackResponse.Code, callbackResponse.Body.String())
	}
	location, err := url.Parse(callbackResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := url.ParseQuery(location.Fragment)
	if err != nil || fragment.Get("oauth_code") == "" {
		t.Fatalf("callback did not return an exchange code: %s", location.String())
	}

	var loginEvent *AuditEvent
	for _, event := range store.ListAuditEvents() {
		if event.Action == "oauth_login" {
			found := event
			loginEvent = &found
			break
		}
	}
	if loginEvent == nil {
		t.Fatalf("successful OAuth login was not audited: %+v", store.ListAuditEvents())
	}
	if loginEvent.ResourceType != "identity-providers" || loginEvent.ResourceID != "idp_audit" ||
		loginEvent.Status != "success" || loginEvent.ActorUserID == "" {
		t.Fatalf("unexpected OAuth login audit event: %+v", *loginEvent)
	}
	if !strings.Contains(loginEvent.AfterSnapshot, `"provider_id":"idp_audit"`) ||
		!strings.Contains(loginEvent.AfterSnapshot, `"provider_type":"oauth2"`) {
		t.Fatalf("OAuth login audit snapshot missing provider context: %s", loginEvent.AfterSnapshot)
	}
	if strings.Contains(loginEvent.AfterSnapshot, "audit-user@example.test") {
		t.Fatalf("OAuth login audit leaked user email: %s", loginEvent.AfterSnapshot)
	}
}
