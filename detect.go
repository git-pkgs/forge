package forges

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DetectForgeType probes a domain to identify which forge software it runs.
// It checks HTTP response headers first, then falls back to API endpoints.
// The domain may include an http:// or https:// prefix; without one, https is
// assumed. If hc is nil, http.DefaultClient is used.
func DetectForgeType(ctx context.Context, domain string, hc ...*http.Client) (ForgeType, error) {
	client := http.DefaultClient
	if len(hc) > 0 && hc[0] != nil {
		client = hc[0]
	}
	baseURL, _, err := normalizeBaseURL(domain)
	if err != nil {
		return Unknown, err
	}

	ft, err := detectFromHeaders(ctx, client, baseURL)
	if err != nil {
		return Unknown, fmt.Errorf("could not detect forge type for %s: %w", baseURL, err)
	}
	if ft != Unknown {
		return ft, nil
	}

	return detectFromAPI(ctx, client, baseURL)
}

func detectFromHeaders(ctx context.Context, client *http.Client, baseURL string) (ForgeType, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return Unknown, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return Unknown, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.Header.Get("X-Forgejo-Version") != "" {
		return Forgejo, nil
	}
	if resp.Header.Get("X-Gitea-Version") != "" {
		return Gitea, nil
	}
	if resp.Header.Get("X-Gitlab-Meta") != "" {
		return GitLab, nil
	}
	if resp.Header.Get("X-GitHub-Request-Id") != "" {
		return GitHub, nil
	}

	return Unknown, nil
}

func detectFromAPI(ctx context.Context, client *http.Client, baseURL string) (ForgeType, error) {
	// Try Forgejo first. It also answers Gitea's /api/v1/version, with a version
	// such as "17.0.2+gitea-1.22.0" that doesn't name Forgejo.
	if ok, err := probeForgejoAPI(ctx, client, baseURL); err == nil && ok {
		return Forgejo, nil
	}

	// Try Gitea /api/v1/version
	if ft, err := probeGiteaAPI(ctx, client, baseURL); err == nil {
		return ft, nil
	}

	// Try GitLab /api/v4/version
	if ok, err := probeURL(ctx, client, baseURL+"/api/v4/version"); err == nil && ok {
		return GitLab, nil
	}

	// Try Gerrit /config/server/version
	if ok, err := probeGerritAPI(ctx, client, baseURL); err == nil && ok {
		return Gerrit, nil
	}

	// Try GitHub Enterprise /api/v3/meta
	if ok, err := probeURL(ctx, client, baseURL+"/api/v3/meta"); err == nil && ok {
		return GitHub, nil
	}

	// Try Tangled knot/appview XRPC endpoint.
	if ok, err := probeURL(ctx, client, baseURL+"/xrpc/sh.tangled.knot.version"); err == nil && ok {
		return Tangled, nil
	}

	if ok, err := probeRadicleAPI(ctx, client, baseURL); err == nil && ok {
		return Radicle, nil
	}

	return Unknown, fmt.Errorf("could not detect forge type for %s", baseURL)
}

// probeForgejoAPI reports whether baseURL serves Forgejo's own API, which
// Gitea doesn't have.
func probeForgejoAPI(ctx context.Context, client *http.Client, baseURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/forgejo/v1/version", nil)
	if err != nil {
		return false, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("status %d", resp.StatusCode)
	}

	var v struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&v); err != nil {
		return false, err
	}
	return v.Version != "", nil
}

func probeGiteaAPI(ctx context.Context, client *http.Client, baseURL string) (ForgeType, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/version", nil)
	if err != nil {
		return Unknown, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return Unknown, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return Unknown, fmt.Errorf("status %d", resp.StatusCode)
	}

	var v struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return Unknown, err
	}

	if strings.Contains(strings.ToLower(v.Version), "forgejo") {
		return Forgejo, nil
	}
	return Gitea, nil
}

func probeGerritAPI(ctx context.Context, client *http.Client, baseURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/config/server/version", nil)
	if err != nil {
		return false, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, err
	}
	body = bytes.TrimPrefix(body, []byte(")]}'\n"))

	var version string
	return json.Unmarshal(body, &version) == nil && version != "", nil
}

// probeRadicleAPI reports whether baseURL serves the radicle-httpd API, whose
// root identifies itself with a service field.
func probeRadicleAPI(ctx context.Context, client *http.Client, baseURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1", nil)
	if err != nil {
		return false, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("status %d", resp.StatusCode)
	}

	var root struct {
		Service string `json:"service"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&root); err != nil {
		return false, err
	}
	return root.Service == "radicle-httpd", nil
}

func probeURL(ctx context.Context, client *http.Client, url string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	return resp.StatusCode == http.StatusOK, nil
}
