package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type oidcDiscoveryDocument struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

// resolveIdentityProviderEndpoints fills missing OIDC endpoints from the
// provider's issuer discovery document. Explicitly configured endpoints remain
// authoritative, so operators can override a provider's published metadata.
func resolveIdentityProviderEndpoints(ctx context.Context, provider AdminResource) (AdminResource, error) {
	if !strings.EqualFold(strings.TrimSpace(stringField(provider.Fields, "provider_type")), "oidc") {
		return provider, nil
	}
	issuer := strings.TrimSpace(stringField(provider.Fields, "issuer_url"))
	if issuer == "" {
		return provider, nil
	}
	missing := false
	for _, key := range []string{"authorize_url", "token_url", "userinfo_url"} {
		if strings.TrimSpace(stringField(provider.Fields, key)) == "" {
			missing = true
			break
		}
	}
	if !missing {
		return provider, nil
	}
	normalizedIssuer, ok := normalizedOIDCIssuer(issuer)
	if !ok {
		return provider, NewHTTPError(http.StatusBadRequest, "identity_provider_incomplete", "Identity provider issuer URL is invalid")
	}
	document, err := fetchOIDCDiscoveryDocument(ctx, normalizedIssuer)
	if err != nil {
		return provider, err
	}
	discoveredIssuer, ok := normalizedOIDCIssuer(document.Issuer)
	if !ok || discoveredIssuer != normalizedIssuer {
		return provider, NewHTTPError(http.StatusBadGateway, "identity_provider_discovery_failed", "OIDC discovery issuer does not match the configured issuer")
	}
	resolved := provider
	resolved.Fields = cloneFields(provider.Fields)
	for field, value := range map[string]string{
		"authorize_url": document.AuthorizationEndpoint,
		"token_url":     document.TokenEndpoint,
		"userinfo_url":  document.UserinfoEndpoint,
	} {
		if strings.TrimSpace(stringField(resolved.Fields, field)) != "" {
			continue
		}
		value = strings.TrimSpace(value)
		if !validIdentityProviderEndpointURL(value) {
			return provider, NewHTTPError(http.StatusBadGateway, "identity_provider_discovery_failed",
				fmt.Sprintf("OIDC discovery document has an invalid %s", field))
		}
		resolved.Fields[field] = value
	}
	return resolved, nil
}

func fetchOIDCDiscoveryDocument(ctx context.Context, issuer string) (oidcDiscoveryDocument, error) {
	discoveryURL := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return oidcDiscoveryDocument{}, NewHTTPError(http.StatusBadGateway, "identity_provider_discovery_failed", "OIDC discovery request failed")
	}
	req.Header.Set("accept", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return oidcDiscoveryDocument{}, NewHTTPError(http.StatusBadGateway, "identity_provider_discovery_failed", "OIDC discovery request failed")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oidcDiscoveryDocument{}, NewHTTPError(http.StatusBadGateway, "identity_provider_discovery_failed",
			fmt.Sprintf("OIDC discovery endpoint returned %d", resp.StatusCode))
	}
	var document oidcDiscoveryDocument
	if err := json.Unmarshal(body, &document); err != nil {
		return oidcDiscoveryDocument{}, NewHTTPError(http.StatusBadGateway, "identity_provider_discovery_failed", "OIDC discovery response is invalid")
	}
	return document, nil
}

func normalizedOIDCIssuer(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return "", false
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", false
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return parsed.String(), true
}

func validIdentityProviderEndpointURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	return parsed.User == nil
}
