package forges

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func assertEqual(t *testing.T, field, want, got string) {
	t.Helper()
	if want != got {
		t.Errorf("%s: want %q, got %q", field, want, got)
	}
}

func assertSliceEqual(t *testing.T, field string, want, got []string) {
	t.Helper()
	if len(want) != len(got) {
		t.Errorf("%s: want %v, got %v", field, want, got)
		return
	}
	for i := range want {
		if want[i] != got[i] {
			t.Errorf("%s[%d]: want %q, got %q", field, i, want[i], got[i])
		}
	}
}

// ParseRepoURL tests

func TestParseRepoURL(t *testing.T) {
	tests := []struct {
		input               string
		domain, owner, repo string
		wantErr             bool
	}{
		{
			input:  "https://github.com/octocat/hello-world",
			domain: "github.com", owner: "octocat", repo: "hello-world",
		},
		{
			input:  "https://github.com/octocat/hello-world.git",
			domain: "github.com", owner: "octocat", repo: "hello-world",
		},
		{
			input:  "https://gitlab.com/group/project/tree/main",
			domain: "gitlab.com", owner: "group/project/tree", repo: "main",
		},
		{
			input:  "https://gitlab.com/group/namespace/repo",
			domain: "gitlab.com", owner: "group/namespace", repo: "repo",
		},
		{
			input:  "git@gitlab.com:group/namespace/repo.git",
			domain: "gitlab.com", owner: "group/namespace", repo: "repo",
		},
		{
			input:  "https://gitlab.com/deeply/nested/group/repo",
			domain: "gitlab.com", owner: "deeply/nested/group", repo: "repo",
		},
		{
			input:  "github.com/user/repo",
			domain: "github.com", owner: "user", repo: "repo",
		},
		{
			input:  "git@github.com:user/repo.git",
			domain: "github.com", owner: "user", repo: "repo",
		},
		{
			input:  "github.com:owner/repo.git",
			domain: "github.com", owner: "owner", repo: "repo",
		},
		{
			input:  "sshuser@github.com:owner/repo.git",
			domain: "github.com", owner: "owner", repo: "repo",
		},
		{
			input:  "git@github.com:123/repo.git",
			domain: "github.com", owner: "123", repo: "repo",
		},
		{
			input:  "https://user:token@github.com/owner/repo.git",
			domain: "github.com", owner: "owner", repo: "repo",
		},
		{
			input:  "ssh://git@[2001:db8::1]:2222/owner/repo.git",
			domain: "2001:db8::1", owner: "owner", repo: "repo",
		},
		{
			input:  "git@[2001:db8::1]:owner/repo.git",
			domain: "2001:db8::1", owner: "owner", repo: "repo",
		},
		{
			input:  "[2001:db8::1]:owner/repo.git",
			domain: "2001:db8::1", owner: "owner", repo: "repo",
		},
		{
			input:  "git@gitlab.com:group/project.git",
			domain: "gitlab.com", owner: "group", repo: "project",
		},
		{
			input:  "https://bitbucket.org/atlassian/stash-example-plugin",
			domain: "bitbucket.org", owner: "atlassian", repo: "stash-example-plugin",
		},
		{
			input:  "http://172.30.0.10:3000/owner/repo.git",
			domain: "172.30.0.10:3000", owner: "owner", repo: "repo",
		},
		{
			input:  "ssh://git@forge.example.com:2222/owner/repo.git",
			domain: "forge.example.com", owner: "owner", repo: "repo",
		},
		{
			input:  "https://GitHub.com/Octocat/Hello-World",
			domain: "github.com", owner: "Octocat", repo: "Hello-World",
		},
		{
			input:  "git@GitLab.com:Group/Project.git",
			domain: "gitlab.com", owner: "Group", repo: "Project",
		},
		{
			input:  "ssh://git@Forge.Example.com:2222/owner/repo.git",
			domain: "forge.example.com", owner: "owner", repo: "repo",
		},
		{
			input:   "",
			wantErr: true,
		},
		{
			input:   "https://github.com/just-owner",
			wantErr: true,
		},
		{
			input:   "git@github.com",
			wantErr: true,
		},
		{
			input:   ":owner/repo",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			domain, owner, repo, err := ParseRepoURL(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertEqual(t, "domain", tt.domain, domain)
			assertEqual(t, "owner", tt.owner, owner)
			assertEqual(t, "repo", tt.repo, repo)
		})
	}
}

// Client routing tests

func TestClientRouting(t *testing.T) {
	mock := &mockForge{repoService: &mockRepoService{}}
	c := NewClient(
		WithForge("github.com", mock),
		WithForge("gitlab.com", mock),
	)

	// Verify registered domains
	for _, domain := range []string{"github.com", "gitlab.com"} {
		if _, err := c.forgeFor(domain); err != nil {
			t.Errorf("expected forge for %s, got error: %v", domain, err)
		}
	}

	// Unregistered domain returns error
	_, err := c.forgeFor("example.com")
	if err == nil {
		t.Error("expected error for unregistered domain")
	}
}

func TestClientFetchRepositoryRoutes(t *testing.T) {
	mock := &mockForge{
		repoService: &mockRepoService{
			repo: &Repository{FullName: "test/repo"},
		},
	}
	c := &Client{
		forges: map[string]Forge{"example.com": mock},
		tokens: make(map[string]string),
	}

	repo, err := c.FetchRepository(context.Background(), "https://example.com/test/repo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.FullName != "test/repo" {
		t.Errorf("expected test/repo, got %s", repo.FullName)
	}
	ms := mock.repoService
	if ms.lastOwner != "test" || ms.lastRepo != "repo" {
		t.Errorf("expected owner=test repo=repo, got owner=%s repo=%s", ms.lastOwner, ms.lastRepo)
	}
}

func TestClientFetchTagsRoutes(t *testing.T) {
	mock := &mockForge{
		repoService: &mockRepoService{
			tags: []Tag{{Name: "v1.0.0", Commit: "abc"}},
		},
	}
	c := &Client{
		forges: map[string]Forge{"example.com": mock},
		tokens: make(map[string]string),
	}

	tags, err := c.FetchTags(context.Background(), "https://example.com/test/repo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tags) != 1 {
		t.Fatalf("expected 1 tag, got %d", len(tags))
	}
}

// Detection tests

func TestDetectForgeTypeUsesProvidedClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-GitHub-Request-Id", "abc123")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Using a custom client should work.
	customClient := srv.Client()
	ft, err := detectFromHeaders(context.Background(), customClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != GitHub {
		t.Errorf("expected GitHub, got %s", ft)
	}
}

func TestDetectForgeTypeAcceptsHTTPURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Forgejo-Version", "7.0.0")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// srv.URL is http://127.0.0.1:PORT — passing it directly must not be
	// rewritten to https.
	ft, err := DetectForgeType(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Forgejo {
		t.Errorf("want Forgejo, got %s", ft)
	}
}

func TestRegisterDomainAcceptsHTTPURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Forgejo-Version", "7.0.0")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var gotBase string
	c := NewClient()
	inputURL := srv.URL + "/forge/"
	err := c.RegisterDomain(context.Background(), inputURL, "tok", ForgeBuilders{
		Gitea: func(baseURL, token string, hc *http.Client) Forge {
			gotBase = baseURL
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterDomain: %v", err)
	}
	if want := srv.URL + "/forge"; gotBase != want {
		t.Errorf("builder got base %q, want %q", gotBase, want)
	}
	// Registry key must be the bare host, not the full URL.
	host := strings.TrimPrefix(srv.URL, "http://")
	if _, err := c.ForgeFor(host); err != nil {
		t.Errorf("ForgeFor(%q) after RegisterDomain(%q): %v", host, inputURL, err)
	}
}

func TestNormalizeBaseURLLowercasesHost(t *testing.T) {
	baseURL, host, err := normalizeBaseURL("HTTPS://Git.Example.com:3000/Forge/")
	if err != nil {
		t.Fatalf("normalizeBaseURL: %v", err)
	}
	assertEqual(t, "baseURL", "https://git.example.com:3000/Forge", baseURL)
	assertEqual(t, "host", "git.example.com:3000", host)
}

func TestNormalizeBaseURLRejectsUnsupportedURLParts(t *testing.T) {
	for _, input := range []string{
		"ftp://forge.example.com",
		"https://user@forge.example.com",
		"https://forge.example.com?query=value",
		"https://forge.example.com#fragment",
	} {
		if _, _, err := normalizeBaseURL(input); err == nil {
			t.Errorf("normalizeBaseURL(%q) should return an error", input)
		}
	}
}

func TestDetectForgeTypeHeaders(t *testing.T) {
	tests := []struct {
		header string
		value  string
		want   ForgeType
	}{
		{"X-GitHub-Request-Id", "abc123", GitHub},
		{"X-Gitlab-Meta", `{"cors":"abc"}`, GitLab},
		{"X-Gitea-Version", "1.21.0", Gitea},
		{"X-Forgejo-Version", "7.0.0", Forgejo},
	}

	for _, tt := range tests {
		t.Run(string(tt.want), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(tt.header, tt.value)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			ft, err := detectFromHeaders(context.Background(), http.DefaultClient, srv.URL)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ft != tt.want {
				t.Errorf("want %s, got %s", tt.want, ft)
			}
		})
	}
}

func TestDetectForgeTypeGiteaAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":"1.21.0"}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Gitea {
		t.Errorf("want Gitea, got %s", ft)
	}
}

func TestDetectForgeTypeForgejoAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":"7.0.0+forgejo"}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Forgejo {
		t.Errorf("want Forgejo, got %s", ft)
	}
}

// Current Forgejo releases answer Gitea's version endpoint with a version that
// doesn't name Forgejo, so only Forgejo's own endpoint tells them apart.
func TestDetectForgeTypeForgejoOwnAPI(t *testing.T) {
	version := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"version":"17.0.2+gitea-1.22.0"}`)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", version)
	mux.HandleFunc("GET /api/forgejo/v1/version", version)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := DetectForgeType(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Forgejo {
		t.Errorf("want Forgejo, got %s", ft)
	}
}

// Arbinel sends Forgejo's version header next to its own.
func TestDetectForgeTypeArbinelHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Forgejo-Version", "17.0.2+gitea-1.22.0")
		w.Header().Set("X-Arbinel-Version", "1.6.0")
	}))
	defer srv.Close()

	ft, err := detectForgeType(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Arbinel {
		t.Errorf("want Arbinel, got %s", ft)
	}
}

// A proxy may serve its own page at the root, so only the API has the header.
func TestDetectForgeTypeArbinelAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html></html>")
	})
	mux.HandleFunc("GET /api/forgejo/v1/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Arbinel-Version", "1.6.0")
		_, _ = fmt.Fprint(w, `{"version":"17.0.2+gitea-1.22.0"}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectForgeType(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Arbinel {
		t.Errorf("want Arbinel, got %s", ft)
	}
}

// Callers outside this module match on Forgejo for Arbinel hosts.
func TestDetectForgeTypeReportsArbinelAsForgejo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Forgejo-Version", "17.0.5+gitea-1.22.0")
		w.Header().Set("X-Arbinel-Version", "1.6.0")
	}))
	defer srv.Close()

	ft, err := DetectForgeType(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Forgejo {
		t.Errorf("want Forgejo, got %s", ft)
	}
}

func TestRegisterDomainArbinel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Arbinel-Version", "1.6.0")
	}))
	defer srv.Close()

	var built string
	builder := func(name string) func(string, string, *http.Client) Forge {
		return func(string, string, *http.Client) Forge {
			built = name
			return &mockForge{}
		}
	}
	tests := []struct {
		want     string
		builders ForgeBuilders
	}{
		{"arbinel", ForgeBuilders{Gitea: builder("gitea"), Arbinel: builder("arbinel")}},
		{"gitea", ForgeBuilders{Gitea: builder("gitea")}},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			built = ""
			if err := NewClient().RegisterDomain(context.Background(), srv.URL, "", tt.builders); err != nil {
				t.Fatalf("RegisterDomain: %v", err)
			}
			if built != tt.want {
				t.Errorf("want the %s builder, got %q", tt.want, built)
			}
		})
	}
}

// A server that answers every path with a web page is not Forgejo.
func TestDetectForgeTypeForgejoCatchAllPage(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html></html>")
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"version":"1.26.0"}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := DetectForgeType(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Gitea {
		t.Errorf("want Gitea, got %s", ft)
	}
}

func TestDetectForgeTypeGitLabAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v4/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":"16.0.0"}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != GitLab {
		t.Errorf("want GitLab, got %s", ft)
	}
}

func TestDetectForgeTypeGitHubAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v4/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v3/meta", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"verifiable_password_authentication": true}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != GitHub {
		t.Errorf("want GitHub, got %s", ft)
	}
}

func TestDetectForgeTypeGerritAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v4/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /config/server/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, ")]}'\n\"3.9.0\"")
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Gerrit {
		t.Errorf("want Gerrit, got %s", ft)
	}
}

func TestDetectForgeTypeTangledAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v4/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v3/meta", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /xrpc/sh.tangled.knot.version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":"0.1.0"}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Tangled {
		t.Errorf("want Tangled, got %s", ft)
	}
}

func radicleDetectMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	for _, p := range []string{"/api/v1/version", "/api/v4/version", "/api/v3/meta", "/config/server/version", "/xrpc/sh.tangled.knot.version"} {
		mux.HandleFunc("GET "+p, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
	}
	mux.HandleFunc("GET /api/v1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"message":"Welcome!","service":"radicle-httpd","version":"0.28.0","apiVersion":"6.2.0","path":"/api/v1"}`)
	})
	return mux
}

func TestDetectForgeTypeRadicleAPI(t *testing.T) {
	srv := httptest.NewServer(radicleDetectMux())
	defer srv.Close()

	ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ft != Radicle {
		t.Errorf("want Radicle, got %s", ft)
	}
}

func TestDetectForgeTypeIgnoresOtherAPIRoot(t *testing.T) {
	mux := radicleDetectMux()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1" {
			_, _ = fmt.Fprint(w, `{"service":"something-else"}`)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()

	if ft, err := detectFromAPI(context.Background(), http.DefaultClient, srv.URL); err == nil {
		t.Fatalf("want detection error, got %s", ft)
	}
}

func TestRegisterDomainRadicle(t *testing.T) {
	srv := httptest.NewServer(radicleDetectMux())
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(WithHTTPClient(&http.Client{
		Transport: rewriteHostTransport{base: base},
	}))

	var gotBaseURL string
	builders := ForgeBuilders{
		GitHub: func(baseURL, token string, hc *http.Client) Forge { return &mockForge{} },
		GitLab: func(baseURL, token string, hc *http.Client) Forge { return &mockForge{} },
		Gitea:  func(baseURL, token string, hc *http.Client) Forge { return &mockForge{} },
	}
	err = client.RegisterDomain(context.Background(), "radicle.example", "", builders)
	if err == nil || !strings.Contains(err.Error(), "no builder registered") || !strings.Contains(err.Error(), "radicle") {
		t.Fatalf("expected missing Radicle builder error, got %v", err)
	}

	builders.Radicle = func(baseURL, token string, hc *http.Client) Forge {
		gotBaseURL = baseURL
		return &mockForge{}
	}
	if err := client.RegisterDomain(context.Background(), "radicle.example", "", builders); err != nil {
		t.Fatalf("RegisterDomain: %v", err)
	}
	if gotBaseURL != "https://radicle.example" {
		t.Errorf("Radicle builder baseURL = %q, want https://radicle.example", gotBaseURL)
	}
}

func TestRegisterDomainGerritMissingBuilderReturnsError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v4/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /config/server/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, ")]}'\n\"3.9.0\"")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(WithHTTPClient(&http.Client{
		Transport: rewriteHostTransport{base: base},
	}))

	err = client.RegisterDomain(context.Background(), "gerrit.example", "", ForgeBuilders{
		GitHub: func(baseURL, token string, hc *http.Client) Forge {
			return &mockForge{}
		},
		GitLab: func(baseURL, token string, hc *http.Client) Forge {
			return &mockForge{}
		},
		Gitea: func(baseURL, token string, hc *http.Client) Forge {
			return &mockForge{}
		},
	})
	if err == nil {
		t.Fatal("expected missing Gerrit builder error")
	}
	if !strings.Contains(err.Error(), "no builder registered") || !strings.Contains(err.Error(), "gerrit") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRegisterDomainTangledMissingBuilderReturnsError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v4/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v3/meta", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /xrpc/sh.tangled.knot.version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":"0.1.0"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(WithHTTPClient(&http.Client{
		Transport: rewriteHostTransport{base: base},
	}))

	err = client.RegisterDomain(context.Background(), "tangled.example", "", ForgeBuilders{
		GitHub: func(baseURL, token string, hc *http.Client) Forge {
			return &mockForge{}
		},
		GitLab: func(baseURL, token string, hc *http.Client) Forge {
			return &mockForge{}
		},
		Gitea: func(baseURL, token string, hc *http.Client) Forge {
			return &mockForge{}
		},
	})
	if err == nil {
		t.Fatal("expected missing Tangled builder error")
	}
	if !strings.Contains(err.Error(), "no builder registered") || !strings.Contains(err.Error(), "tangled") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDetectionMissingBuilderReturnsError(t *testing.T) {
	stub := func(string, string, *http.Client) Forge { return &mockForge{} }
	tests := []struct {
		name     string
		header   string
		value    string
		builders ForgeBuilders
	}{
		{"github", "X-GitHub-Request-Id", "abc123", ForgeBuilders{GitLab: stub, Gitea: stub}},
		{"gitlab", "X-Gitlab-Meta", `{"cors":"abc"}`, ForgeBuilders{GitHub: stub, Gitea: stub}},
		{"gitea", "X-Gitea-Version", "1.21.0", ForgeBuilders{GitHub: stub, GitLab: stub}},
		{"forgejo", "X-Forgejo-Version", "7.0.0", ForgeBuilders{GitHub: stub, GitLab: stub}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(tt.header, tt.value)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			base, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			c := NewClient(
				WithHTTPClient(&http.Client{Transport: rewriteHostTransport{base: base}}),
				WithDetection(tt.builders),
			)

			_, _, _, err = c.ForgeForURL(context.Background(), "https://git.example.com/owner/repo")
			if err == nil || !strings.Contains(err.Error(), "no builder registered") || !strings.Contains(err.Error(), tt.name) {
				t.Fatalf("ForgeForURL error = %v, want missing %s builder error", err, tt.name)
			}
			if _, err := c.ForgeFor("git.example.com"); err == nil {
				t.Error("git.example.com was registered, want no registration")
			}
		})
	}
}

type rewriteHostTransport struct {
	base *url.URL
}

func (t rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.base.Scheme
	clone.URL.Host = t.base.Host
	return http.DefaultTransport.RoundTrip(clone)
}

// detectionTransport identifies every host as Gitea and records the requested
// URLs. It lets tests exercise https and scp-like URLs without a real server.
type detectionTransport struct {
	urls []string
}

func (rt *detectionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.urls = append(rt.urls, req.URL.String())
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"X-Gitea-Version": []string{"1.22.0"}},
		Body:       http.NoBody,
		Request:    req,
	}, nil
}

func TestForgeForURLWithoutDetectionDoesNotProbe(t *testing.T) {
	rt := &detectionTransport{}
	c := NewClient(WithHTTPClient(&http.Client{Transport: rt}))

	_, _, _, err := c.ForgeForURL(context.Background(), "https://git.example.com/owner/repo")
	if err == nil || !strings.Contains(err.Error(), "no forge registered") {
		t.Fatalf("ForgeForURL error = %v, want no forge registered", err)
	}
	if len(rt.urls) != 0 {
		t.Errorf("probed %v, want no requests", rt.urls)
	}
}

func TestForgeForURLDetection(t *testing.T) {
	tests := []struct {
		name        string
		repoURL     string
		wantDomain  string
		wantBaseURL string
	}{
		{"https", "https://git.example.com/owner/repo.git", "git.example.com", "https://git.example.com"},
		{"http with port", "http://git.example.com:3000/owner/repo", "git.example.com:3000", "https://git.example.com:3000"},
		{"uppercase http scheme", "HTTP://git.example.com/owner/repo", "git.example.com", "https://git.example.com"},
		{"bare host", "git.example.com/owner/repo", "git.example.com", "https://git.example.com"},
		{"scp-like", "git@git.example.com:owner/repo.git", "git.example.com", "https://git.example.com"},
		{"ssh with port", "ssh://git@git.example.com:2222/owner/repo.git", "git.example.com", "https://git.example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBaseURL, gotToken string
			want := &mockForge{}
			rt := &detectionTransport{}
			c := NewClient(
				WithHTTPClient(&http.Client{Transport: rt}),
				WithToken(tt.wantDomain, "tok"),
				WithDetection(ForgeBuilders{
					Gitea: func(baseURL, token string, _ *http.Client) Forge {
						gotBaseURL, gotToken = baseURL, token
						return want
					},
				}),
			)

			f, owner, repo, err := c.ForgeForURL(context.Background(), tt.repoURL)
			if err != nil {
				t.Fatalf("ForgeForURL: %v", err)
			}
			if f != Forge(want) {
				t.Errorf("forge = %T, want the built forge", f)
			}
			assertEqual(t, "owner", "owner", owner)
			assertEqual(t, "repo", "repo", repo)
			assertEqual(t, "baseURL", tt.wantBaseURL, gotBaseURL)
			assertEqual(t, "token", "tok", gotToken)
			if _, err := c.ForgeFor(tt.wantDomain); err != nil {
				t.Errorf("ForgeFor(%q): %v", tt.wantDomain, err)
			}
			for _, u := range rt.urls {
				if !strings.HasPrefix(u, "https://") {
					t.Errorf("probed %q, want https", u)
				}
			}
		})
	}
}

func TestListRepositoriesDoesNotDetectSchemeDomain(t *testing.T) {
	rt := &detectionTransport{}
	c := NewClient(
		WithHTTPClient(&http.Client{Transport: rt}),
		WithDetection(ForgeBuilders{Gitea: func(string, string, *http.Client) Forge { return &mockForge{} }}),
	)
	if _, err := c.ListRepositories(context.Background(), "http://git.example.com", "owner", ListRepoOpts{}); err == nil {
		t.Fatal("expected error for a domain with a scheme")
	}
	if len(rt.urls) != 0 {
		t.Errorf("probed %v, want no requests", rt.urls)
	}
	if _, err := c.ForgeFor("git.example.com"); err == nil {
		t.Error("git.example.com was registered, want no registration")
	}
}

func TestForgeForURLInvalidURL(t *testing.T) {
	rt := &detectionTransport{}
	c := NewClient(WithHTTPClient(&http.Client{Transport: rt}), WithDetection(ForgeBuilders{}))
	if _, _, _, err := c.ForgeForURL(context.Background(), "https://git.example.com/owner"); err == nil {
		t.Fatal("expected error for URL without a repo")
	}
	if len(rt.urls) != 0 {
		t.Errorf("probed %v, want no requests", rt.urls)
	}
}

func TestClientMethodsDetectOnFirstUse(t *testing.T) {
	builders := ForgeBuilders{
		Gitea: func(string, string, *http.Client) Forge {
			return &mockForge{
				repoService: &mockRepoService{
					repos: []Repository{{FullName: "owner/repo"}},
					tags:  []Tag{{Name: "v1"}},
					repo:  &Repository{FullName: "owner/repo"},
				},
				commitService: &mockCommitService{sha: "abc"},
				attestations: &mockAttestationService{
					attestations: []Attestation{{ID: "1"}},
					bundle:       json.RawMessage(`{"n":1}`),
				},
			}
		},
	}
	newClient := func() *Client {
		return NewClient(WithHTTPClient(&http.Client{Transport: &detectionTransport{}}), WithDetection(builders))
	}
	ctx := context.Background()
	repoURL := "https://git.example.com/owner/repo"

	if r, err := newClient().FetchRepository(ctx, repoURL); err != nil || r.FullName != "owner/repo" {
		t.Errorf("FetchRepository = %+v, %v", r, err)
	}
	if tags, err := newClient().FetchTags(ctx, repoURL); err != nil || len(tags) != 1 {
		t.Errorf("FetchTags = %+v, %v", tags, err)
	}
	if repos, err := newClient().ListRepositories(ctx, "git.example.com", "owner", ListRepoOpts{}); err != nil || len(repos) != 1 {
		t.Errorf("ListRepositories = %+v, %v", repos, err)
	}
	if sha, err := newClient().ResolveCommit(ctx, repoURL, "main"); err != nil || sha != "abc" {
		t.Errorf("ResolveCommit = %q, %v", sha, err)
	}
	if atts, err := newClient().ListAttestations(ctx, repoURL, "sha256:"+testDigestHex, ListAttestationOpts{}); err != nil || len(atts) != 1 {
		t.Errorf("ListAttestations = %+v, %v", atts, err)
	}
	if bundle, err := newClient().DownloadAttestation(ctx, repoURL, Attestation{ID: "1"}); err != nil || string(bundle) != `{"n":1}` {
		t.Errorf("DownloadAttestation = %s, %v", bundle, err)
	}
}

func TestTokensReturnsCopy(t *testing.T) {
	c := NewClient(WithToken("github.com", "tok"))
	c.Tokens()["github.com"] = "changed"
	assertEqual(t, "token", "tok", c.Tokens()["github.com"])
}

func TestClientMatchesDomainsCaseInsensitively(t *testing.T) {
	mock := &mockForge{repoService: &mockRepoService{repos: []Repository{{FullName: "org/repo"}}}}
	rt := &detectionTransport{}
	c := NewClient(
		WithHTTPClient(&http.Client{Transport: rt}),
		WithForge("Example.com", mock),
		WithToken("Example.com", "tok"),
		WithDetection(ForgeBuilders{Gitea: func(string, string, *http.Client) Forge { return &mockForge{} }}),
	)

	if f, err := c.ForgeFor("EXAMPLE.COM"); err != nil || f != Forge(mock) {
		t.Errorf("ForgeFor = %T, %v, want the registered forge", f, err)
	}
	if repos, err := c.ListRepositories(context.Background(), "EXAMPLE.com", "org", ListRepoOpts{}); err != nil || len(repos) != 1 {
		t.Errorf("ListRepositories = %+v, %v", repos, err)
	}
	if f, _, _, err := c.ForgeForURL(context.Background(), "https://eXample.COM/org/repo"); err != nil || f != Forge(mock) {
		t.Errorf("ForgeForURL = %T, %v, want the registered forge", f, err)
	}
	assertEqual(t, "token", "tok", c.Tokens()["example.com"])
	if len(rt.urls) != 0 {
		t.Errorf("probed %v, want no requests", rt.urls)
	}
}

func TestClientFollowsHostAlias(t *testing.T) {
	attestations := &mockAttestationService{
		attestations: []Attestation{{ID: "1"}},
		bundle:       json.RawMessage(`{"n":1}`),
	}
	mock := &mockForge{
		repoService:  &mockRepoService{repos: []Repository{{FullName: "org/repo"}}},
		attestations: attestations,
	}
	rt := &detectionTransport{}
	c := NewClient(
		WithHTTPClient(&http.Client{Transport: rt}),
		WithForge("forge.example", mock),
		WithHostAlias("Git.Forge.Example", "forge.example"),
		WithDetection(ForgeBuilders{Gitea: func(string, string, *http.Client) Forge { return &mockForge{} }}),
	)

	for _, repoURL := range []string{
		"https://git.forge.example/org/repo.git",
		"git@GIT.forge.example:org/repo.git",
	} {
		f, owner, repo, err := c.ForgeForURL(context.Background(), repoURL)
		if err != nil || f != Forge(mock) {
			t.Errorf("ForgeForURL(%q) = %T, %v, want the aliased forge", repoURL, f, err)
		}
		assertEqual(t, "owner", "org", owner)
		assertEqual(t, "repo", "repo", repo)
	}
	if repos, err := c.ListRepositories(context.Background(), "git.forge.example", "org", ListRepoOpts{}); err != nil || len(repos) != 1 {
		t.Errorf("ListRepositories = %+v, %v", repos, err)
	}
	repoURL := "https://git.forge.example/org/repo"
	if atts, err := c.ListAttestations(context.Background(), repoURL, "sha256:"+testDigestHex, ListAttestationOpts{}); err != nil || len(atts) != 1 {
		t.Errorf("ListAttestations = %+v, %v", atts, err)
	}
	if bundle, err := c.DownloadAttestation(context.Background(), repoURL, Attestation{ID: "1"}); err != nil || string(bundle) != `{"n":1}` {
		t.Errorf("DownloadAttestation = %s, %v", bundle, err)
	}
	assertEqual(t, "owner", "org", attestations.lastOwner)
	assertEqual(t, "repo", "repo", attestations.lastRepo)
	if len(rt.urls) != 0 {
		t.Errorf("probed %v, want no requests", rt.urls)
	}
}

func TestListRepositoriesTrailingSlashKeepsRegistration(t *testing.T) {
	mock := &mockForge{repoService: &mockRepoService{repos: []Repository{{FullName: "org/repo"}}}}
	rt := &detectionTransport{}
	c := NewClient(
		WithHTTPClient(&http.Client{Transport: rt}),
		WithForge("git.example.com", mock),
		WithToken("git.example.com", "tok"),
		WithDetection(ForgeBuilders{Gitea: func(string, string, *http.Client) Forge { return &mockForge{} }}),
	)

	repos, err := c.ListRepositories(context.Background(), "Git.Example.com/", "org", ListRepoOpts{})
	if err != nil || len(repos) != 1 {
		t.Fatalf("ListRepositories = %+v, %v", repos, err)
	}
	if f, err := c.ForgeFor("git.example.com"); err != nil || f != Forge(mock) {
		t.Errorf("ForgeFor = %T, %v, want the registered forge", f, err)
	}
	assertEqual(t, "token", "tok", c.Tokens()["git.example.com"])
	if len(rt.urls) != 0 {
		t.Errorf("probed %v, want no requests", rt.urls)
	}
}

func TestClientListRepositoriesRoutes(t *testing.T) {
	mock := &mockForge{
		repoService: &mockRepoService{
			repos: []Repository{
				{FullName: "org/repo-a"},
				{FullName: "org/repo-b"},
			},
		},
	}
	c := &Client{
		forges: map[string]Forge{"example.com": mock},
		tokens: make(map[string]string),
	}

	repos, err := c.ListRepositories(context.Background(), "example.com", "org", ListRepoOpts{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}
	if mock.repoService.lastOwner != "org" {
		t.Errorf("expected owner=org, got %s", mock.repoService.lastOwner)
	}
}

func TestFilterRepos(t *testing.T) {
	repos := []Repository{
		{FullName: "org/active", Archived: false, Fork: false},
		{FullName: "org/archived", Archived: true, Fork: false},
		{FullName: "org/fork", Archived: false, Fork: true},
		{FullName: "org/archived-fork", Archived: true, Fork: true},
	}

	tests := []struct {
		name string
		opts ListRepoOpts
		want []string
	}{
		{"include all", ListRepoOpts{}, []string{"org/active", "org/archived", "org/fork", "org/archived-fork"}},
		{"exclude archived", ListRepoOpts{Archived: ArchivedExclude}, []string{"org/active", "org/fork"}},
		{"only archived", ListRepoOpts{Archived: ArchivedOnly}, []string{"org/archived", "org/archived-fork"}},
		{"exclude forks", ListRepoOpts{Forks: ForkExclude}, []string{"org/active", "org/archived"}},
		{"only forks", ListRepoOpts{Forks: ForkOnly}, []string{"org/fork", "org/archived-fork"}},
		{"exclude both", ListRepoOpts{Archived: ArchivedExclude, Forks: ForkExclude}, []string{"org/active"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := make([]Repository, len(repos))
			copy(input, repos)
			got := FilterRepos(input, tt.opts)
			var names []string
			for _, r := range got {
				names = append(names, r.FullName)
			}
			assertSliceEqual(t, "repos", tt.want, names)
		})
	}
}

// Mock forge for routing tests

type mockForge struct {
	repoService      *mockRepoService
	issueService     *mockIssueService
	prService        *mockPRService
	labelService     *mockLabelService
	milestoneService *mockMilestoneService
	releaseService   *mockReleaseService
	ciService        *mockCIService
	branchService    *mockBranchService
	deployKeyService *mockDeployKeyService
	secretService    *mockSecretService
	reviewService    *mockReviewService
	commitService    *mockCommitService
	attestations     *mockAttestationService
}

func (m *mockForge) Repos() RepoService {
	return m.repoService
}

func (m *mockForge) Issues() IssueService {
	if m.issueService != nil {
		return m.issueService
	}
	return &mockIssueService{}
}

func (m *mockForge) PullRequests() PullRequestService {
	if m.prService != nil {
		return m.prService
	}
	return &mockPRService{}
}

func (m *mockForge) Labels() LabelService {
	if m.labelService != nil {
		return m.labelService
	}
	return &mockLabelService{}
}

func (m *mockForge) Milestones() MilestoneService {
	if m.milestoneService != nil {
		return m.milestoneService
	}
	return &mockMilestoneService{}
}

func (m *mockForge) Releases() ReleaseService {
	if m.releaseService != nil {
		return m.releaseService
	}
	return &mockReleaseService{}
}

func (m *mockForge) CI() CIService {
	if m.ciService != nil {
		return m.ciService
	}
	return &mockCIService{}
}

func (m *mockForge) Branches() BranchService {
	if m.branchService != nil {
		return m.branchService
	}
	return &mockBranchService{}
}

func (m *mockForge) DeployKeys() DeployKeyService {
	if m.deployKeyService != nil {
		return m.deployKeyService
	}
	return &mockDeployKeyService{}
}

func (m *mockForge) Webhooks() WebhookService {
	return &mockWebhookService{}
}

func (m *mockForge) Secrets() SecretService {
	if m.secretService != nil {
		return m.secretService
	}
	return &mockSecretService{}
}

func (m *mockForge) Notifications() NotificationService {
	return &mockNotificationService{}
}

type mockNotificationService struct{}

func (m *mockNotificationService) List(_ context.Context, opts ListNotificationOpts) ([]Notification, error) {
	return nil, nil
}
func (m *mockNotificationService) MarkRead(_ context.Context, opts MarkNotificationOpts) error {
	return nil
}
func (m *mockNotificationService) Get(_ context.Context, id string) (*Notification, error) {
	return nil, nil
}
func (m *mockNotificationService) GetRepoSubscription(_ context.Context, owner, repo string) (*Subscription, error) {
	return nil, nil
}
func (m *mockNotificationService) SetRepoSubscription(_ context.Context, owner, repo string, opts SetSubscriptionOpts) (*Subscription, error) {
	return nil, nil
}
func (m *mockNotificationService) DeleteRepoSubscription(_ context.Context, owner, repo string) error {
	return nil
}
func (m *mockNotificationService) GetThreadSubscription(_ context.Context, id string) (*Subscription, error) {
	return nil, nil
}
func (m *mockNotificationService) SetThreadSubscription(_ context.Context, id string, opts SetSubscriptionOpts) (*Subscription, error) {
	return nil, nil
}
func (m *mockNotificationService) DeleteThreadSubscription(_ context.Context, id string) error {
	return nil
}

func (m *mockForge) Reviews() ReviewService {
	if m.reviewService != nil {
		return m.reviewService
	}
	return &mockReviewService{}
}

func (m *mockForge) Files() FileService {
	return &mockFileService{}
}

func (m *mockForge) Collaborators() CollaboratorService {
	return &mockCollaboratorService{}
}

func (m *mockForge) CommitStatuses() CommitStatusService {
	return &mockCommitStatusService{}
}

type mockCheckRunService struct{}

func (m *mockCheckRunService) List(context.Context, string, string, string) ([]CheckRun, error) {
	return nil, nil
}

func (m *mockForge) CheckRuns() CheckRunService {
	return &mockCheckRunService{}
}

func (m *mockForge) Commits() CommitService {
	if m.commitService != nil {
		return m.commitService
	}
	return &mockCommitService{}
}

func (m *mockForge) Attestations() AttestationService {
	if m.attestations != nil {
		return m.attestations
	}
	return &mockAttestationService{}
}

func (m *mockForge) GetRateLimit(_ context.Context) (*RateLimit, error) {
	return nil, ErrNotSupported
}

func (m *mockForge) GetAuthenticatedUser(_ context.Context) (*User, error) {
	return nil, ErrNotSupported
}

func (m *mockForge) ParsePath(_ []string) (*ResourceRef, error) {
	return &ResourceRef{}, nil
}

type mockFileService struct{}

func (m *mockFileService) Get(_ context.Context, _, _, _, _ string) (*FileContent, error) {
	return nil, nil
}

func (m *mockFileService) List(_ context.Context, _, _, _, _ string) ([]FileEntry, error) {
	return nil, nil
}

type mockCollaboratorService struct{}

func (m *mockCollaboratorService) List(_ context.Context, _, _ string, _ ListCollaboratorOpts) ([]Collaborator, error) {
	return nil, nil
}

func (m *mockCollaboratorService) Add(_ context.Context, _, _, _ string, _ AddCollaboratorOpts) error {
	return nil
}

func (m *mockCollaboratorService) Remove(_ context.Context, _, _, _ string) error {
	return nil
}

type mockWebhookService struct{}

func (m *mockWebhookService) List(_ context.Context, _, _ string, _ ListWebhookOpts) ([]Webhook, error) {
	return nil, nil
}

func (m *mockWebhookService) Get(_ context.Context, _, _ string, _ int64) (*Webhook, error) {
	return nil, nil
}

func (m *mockWebhookService) Create(_ context.Context, _, _ string, _ CreateWebhookOpts) (*Webhook, error) {
	return nil, nil
}

func (m *mockWebhookService) Delete(_ context.Context, _, _ string, _ int64) error {
	return nil
}

func (m *mockWebhookService) ParseEvent(_ *http.Request, _ string) (*WebhookEvent, error) {
	return nil, nil
}

type mockCommitStatusService struct{}

func (m *mockCommitStatusService) List(_ context.Context, _, _, _ string) ([]CommitStatus, error) {
	return nil, nil
}

func (m *mockCommitStatusService) Set(_ context.Context, _, _, _ string, _ SetCommitStatusOpts) (*CommitStatus, error) {
	return nil, nil
}

type mockCommitService struct {
	sha       string
	err       error
	lastOwner string
	lastRepo  string
	lastRef   string
}

func (m *mockCommitService) ResolveCommit(_ context.Context, owner, repo, ref string) (string, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastRef = ref
	return m.sha, m.err
}

type mockAttestationService struct {
	attestations []Attestation
	bundle       json.RawMessage
	lastOwner    string
	lastRepo     string
	lastDigest   string
	lastOpts     ListAttestationOpts
	lastAtt      Attestation
}

func (m *mockAttestationService) List(_ context.Context, owner, repo, digest string, opts ListAttestationOpts) ([]Attestation, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastDigest = digest
	m.lastOpts = opts
	return m.attestations, nil
}

func (m *mockAttestationService) Download(_ context.Context, owner, repo string, att Attestation) (json.RawMessage, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastAtt = att
	return m.bundle, nil
}

type mockRepoService struct {
	repo      *Repository
	repos     []Repository
	tags      []Tag
	lastOwner string
	lastRepo  string
}

func (m *mockRepoService) Get(_ context.Context, owner, repo string) (*Repository, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.repo, nil
}

func (m *mockRepoService) List(_ context.Context, owner string, opts ListRepoOpts) ([]Repository, error) {
	m.lastOwner = owner
	return m.repos, nil
}

func (m *mockRepoService) Create(_ context.Context, opts CreateRepoOpts) (*Repository, error) {
	return m.repo, nil
}

func (m *mockRepoService) Edit(_ context.Context, owner, repo string, opts EditRepoOpts) (*Repository, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.repo, nil
}

func (m *mockRepoService) Delete(_ context.Context, owner, repo string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	return nil
}

func (m *mockRepoService) Fork(_ context.Context, owner, repo string, opts ForkRepoOpts) (*Repository, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.repo, nil
}

func (m *mockRepoService) ListForks(_ context.Context, owner, repo string, opts ListForksOpts) ([]Repository, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.repos, nil
}

func (m *mockRepoService) ListTags(_ context.Context, owner, repo string) ([]Tag, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.tags, nil
}

func (m *mockRepoService) ListContributors(_ context.Context, owner, repo string) ([]Contributor, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return nil, nil
}

func (m *mockRepoService) Search(_ context.Context, opts SearchRepoOpts) ([]Repository, error) {
	return m.repos, nil
}

func (m *mockRepoService) SettingsURL(repoHTMLURL string) string {
	return repoHTMLURL + "/settings"
}

func (m *mockRepoService) WikiURL(repoHTMLURL string) string {
	return repoHTMLURL + "/wiki"
}

func (m *mockRepoService) ActionsURL(repoHTMLURL string) string {
	return repoHTMLURL + "/actions"
}

func (m *mockRepoService) ReleasesURL(repoHTMLURL string) string {
	return repoHTMLURL + "/releases"
}

func (m *mockRepoService) BlobURL(repoHTMLURL, ref, path string) string {
	return repoHTMLURL + "/blob/" + ref + "/" + path
}

type mockIssueService struct {
	issue      *Issue
	issues     []Issue
	comment    *Comment
	comments   []Comment
	lastOwner  string
	lastRepo   string
	lastNumber int
}

func (m *mockIssueService) Get(_ context.Context, owner, repo string, number int) (*Issue, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.issue, nil
}

func (m *mockIssueService) List(_ context.Context, owner, repo string, opts ListIssueOpts) ([]Issue, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.issues, nil
}

func (m *mockIssueService) Create(_ context.Context, owner, repo string, opts CreateIssueOpts) (*Issue, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.issue, nil
}

func (m *mockIssueService) Update(_ context.Context, owner, repo string, number int, opts UpdateIssueOpts) (*Issue, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.issue, nil
}

func (m *mockIssueService) Close(_ context.Context, owner, repo string, number int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockIssueService) Reopen(_ context.Context, owner, repo string, number int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockIssueService) Delete(_ context.Context, owner, repo string, number int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockIssueService) CreateComment(_ context.Context, owner, repo string, number int, body string) (*Comment, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.comment, nil
}

func (m *mockIssueService) ListComments(_ context.Context, owner, repo string, number int) ([]Comment, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.comments, nil
}

func (m *mockIssueService) ListReactions(_ context.Context, owner, repo string, number int, commentID int64) ([]Reaction, error) {
	return nil, nil
}

func (m *mockIssueService) AddReaction(_ context.Context, owner, repo string, number int, commentID int64, reaction string) (*Reaction, error) {
	return nil, nil
}

func (m *mockIssueService) ListURL(repoHTMLURL string) string {
	return repoHTMLURL + "/issues"
}

type mockPRService struct {
	pr         *PullRequest
	prs        []PullRequest
	comment    *Comment
	comments   []Comment
	diff       string
	lastOwner  string
	lastRepo   string
	lastNumber int
}

func (m *mockPRService) Get(_ context.Context, owner, repo string, number int) (*PullRequest, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.pr, nil
}

func (m *mockPRService) List(_ context.Context, owner, repo string, opts ListPROpts) ([]PullRequest, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.prs, nil
}

func (m *mockPRService) Create(_ context.Context, owner, repo string, opts CreatePROpts) (*PullRequest, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.pr, nil
}

func (m *mockPRService) Update(_ context.Context, owner, repo string, number int, opts UpdatePROpts) (*PullRequest, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.pr, nil
}

func (m *mockPRService) Close(_ context.Context, owner, repo string, number int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockPRService) Reopen(_ context.Context, owner, repo string, number int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockPRService) Merge(_ context.Context, owner, repo string, number int, opts MergePROpts) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockPRService) Diff(_ context.Context, owner, repo string, number int) (string, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.diff, nil
}

func (m *mockPRService) CreateComment(_ context.Context, owner, repo string, number int, body string) (*Comment, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.comment, nil
}

func (m *mockPRService) ListComments(_ context.Context, owner, repo string, number int) ([]Comment, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.comments, nil
}

func (m *mockPRService) ListReactions(_ context.Context, owner, repo string, number int, commentID int64) ([]Reaction, error) {
	return nil, nil
}

func (m *mockPRService) AddReaction(_ context.Context, owner, repo string, number int, commentID int64, reaction string) (*Reaction, error) {
	return nil, nil
}

func (m *mockPRService) ListURL(repoHTMLURL string) string {
	return repoHTMLURL + "/pulls"
}

type mockLabelService struct {
	label     *Label
	labels    []Label
	lastOwner string
	lastRepo  string
	lastName  string
}

func (m *mockLabelService) List(_ context.Context, owner, repo string, opts ListLabelOpts) ([]Label, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.labels, nil
}

func (m *mockLabelService) Get(_ context.Context, owner, repo, name string) (*Label, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = name
	return m.label, nil
}

func (m *mockLabelService) Create(_ context.Context, owner, repo string, opts CreateLabelOpts) (*Label, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.label, nil
}

func (m *mockLabelService) Update(_ context.Context, owner, repo, name string, opts UpdateLabelOpts) (*Label, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = name
	return m.label, nil
}

func (m *mockLabelService) Delete(_ context.Context, owner, repo, name string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = name
	return nil
}

func (m *mockLabelService) ListURL(repoHTMLURL string) string {
	return repoHTMLURL + "/labels"
}

type mockMilestoneService struct {
	milestone  *Milestone
	milestones []Milestone
	lastOwner  string
	lastRepo   string
	lastID     int
}

func (m *mockMilestoneService) List(_ context.Context, owner, repo string, opts ListMilestoneOpts) ([]Milestone, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.milestones, nil
}

func (m *mockMilestoneService) Get(_ context.Context, owner, repo string, id int) (*Milestone, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return m.milestone, nil
}

func (m *mockMilestoneService) Create(_ context.Context, owner, repo string, opts CreateMilestoneOpts) (*Milestone, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.milestone, nil
}

func (m *mockMilestoneService) Update(_ context.Context, owner, repo string, id int, opts UpdateMilestoneOpts) (*Milestone, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return m.milestone, nil
}

func (m *mockMilestoneService) Close(_ context.Context, owner, repo string, id int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return nil
}

func (m *mockMilestoneService) Reopen(_ context.Context, owner, repo string, id int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return nil
}

func (m *mockMilestoneService) Delete(_ context.Context, owner, repo string, id int) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return nil
}

type mockReleaseService struct {
	release   *Release
	releases  []Release
	asset     *ReleaseAsset
	lastOwner string
	lastRepo  string
	lastTag   string
}

func (m *mockReleaseService) List(_ context.Context, owner, repo string, opts ListReleaseOpts) ([]Release, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.releases, nil
}

func (m *mockReleaseService) Get(_ context.Context, owner, repo, tag string) (*Release, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastTag = tag
	return m.release, nil
}

func (m *mockReleaseService) GetLatest(_ context.Context, owner, repo string) (*Release, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.release, nil
}

func (m *mockReleaseService) Create(_ context.Context, owner, repo string, opts CreateReleaseOpts) (*Release, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.release, nil
}

func (m *mockReleaseService) Update(_ context.Context, owner, repo, tag string, opts UpdateReleaseOpts) (*Release, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastTag = tag
	return m.release, nil
}

func (m *mockReleaseService) Delete(_ context.Context, owner, repo, tag string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastTag = tag
	return nil
}

func (m *mockReleaseService) UploadAsset(_ context.Context, owner, repo, tag string, _ *os.File) (*ReleaseAsset, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastTag = tag
	return m.asset, nil
}

func (m *mockReleaseService) DownloadAsset(_ context.Context, owner, repo string, _ int64) (io.ReadCloser, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return nil, nil
}

type mockCIService struct {
	run       *CIRun
	runs      []CIRun
	lastOwner string
	lastRepo  string
	lastRunID int64
}

func (m *mockCIService) ListRuns(_ context.Context, owner, repo string, opts ListCIRunOpts) ([]CIRun, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.runs, nil
}

func (m *mockCIService) GetRun(_ context.Context, owner, repo string, runID int64) (*CIRun, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastRunID = runID
	return m.run, nil
}

func (m *mockCIService) TriggerRun(_ context.Context, owner, repo string, opts TriggerCIRunOpts) error {
	m.lastOwner = owner
	m.lastRepo = repo
	return nil
}

func (m *mockCIService) CancelRun(_ context.Context, owner, repo string, runID int64) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastRunID = runID
	return nil
}

func (m *mockCIService) RetryRun(_ context.Context, owner, repo string, runID int64) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastRunID = runID
	return nil
}

func (m *mockCIService) GetJobLog(_ context.Context, owner, repo string, jobID int64) (io.ReadCloser, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return nil, nil
}

type mockBranchService struct {
	branch    *Branch
	branches  []Branch
	lastOwner string
	lastRepo  string
	lastName  string
}

func (m *mockBranchService) List(_ context.Context, owner, repo string, opts ListBranchOpts) ([]Branch, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.branches, nil
}

func (m *mockBranchService) Create(_ context.Context, owner, repo, name, from string) (*Branch, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = name
	return m.branch, nil
}

func (m *mockBranchService) Delete(_ context.Context, owner, repo, name string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = name
	return nil
}

type mockDeployKeyService struct {
	key       *DeployKey
	keys      []DeployKey
	lastOwner string
	lastRepo  string
	lastID    int64
}

func (m *mockDeployKeyService) List(_ context.Context, owner, repo string, opts ListDeployKeyOpts) ([]DeployKey, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.keys, nil
}

func (m *mockDeployKeyService) Get(_ context.Context, owner, repo string, id int64) (*DeployKey, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return m.key, nil
}

func (m *mockDeployKeyService) Create(_ context.Context, owner, repo string, opts CreateDeployKeyOpts) (*DeployKey, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.key, nil
}

func (m *mockDeployKeyService) Delete(_ context.Context, owner, repo string, id int64) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastID = id
	return nil
}

type mockSecretService struct {
	secrets   []Secret
	lastOwner string
	lastRepo  string
	lastName  string
}

func (m *mockSecretService) List(_ context.Context, owner, repo string, opts ListSecretOpts) ([]Secret, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	return m.secrets, nil
}

func (m *mockSecretService) Set(_ context.Context, owner, repo string, opts SetSecretOpts) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = opts.Name
	return nil
}

func (m *mockSecretService) Delete(_ context.Context, owner, repo, name string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastName = name
	return nil
}

type mockReviewService struct {
	review     *Review
	reviews    []Review
	lastOwner  string
	lastRepo   string
	lastNumber int
}

func (m *mockReviewService) List(_ context.Context, owner, repo string, number int, opts ListReviewOpts) ([]Review, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.reviews, nil
}

func (m *mockReviewService) Submit(_ context.Context, owner, repo string, number int, opts SubmitReviewOpts) (*Review, error) {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return m.review, nil
}

func (m *mockReviewService) RequestReviewers(_ context.Context, owner, repo string, number int, users []string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func (m *mockReviewService) RemoveReviewers(_ context.Context, owner, repo string, number int, users []string) error {
	m.lastOwner = owner
	m.lastRepo = repo
	m.lastNumber = number
	return nil
}

func TestRegisterDomainBuilderMayUseClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Gitea-Version", "1.21.0")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(WithHTTPClient(&http.Client{Transport: rewriteHostTransport{base: base}}))

	done := make(chan error, 1)
	go func() {
		done <- c.RegisterDomain(context.Background(), "git.example.com", "tok", ForgeBuilders{
			Gitea: func(string, string, *http.Client) Forge {
				_ = c.Tokens()
				_, _ = c.ForgeFor("git.example.com")
				return &mockForge{}
			},
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RegisterDomain: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RegisterDomain deadlocked when the builder called back into the Client")
	}
	if _, err := c.ForgeFor("git.example.com"); err != nil {
		t.Errorf("ForgeFor after RegisterDomain: %v", err)
	}
	if got := c.Tokens()["git.example.com"]; got != "tok" {
		t.Errorf("token = %q, want tok", got)
	}
}
