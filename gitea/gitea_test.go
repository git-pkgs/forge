package gitea

import (
	"context"
	"encoding/json"
	"fmt"
	forge "github.com/git-pkgs/forge"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// giteaVersionHandler serves the /api/v1/version endpoint that the Gitea SDK
// queries to gate API features by server version.
func giteaVersionHandler(w http.ResponseWriter, r *http.Request) {
	_, _ = fmt.Fprintf(w, `{"version":"1.26.0"}`)
}

func TestNewWithUnreachableHostDoesNotPanic(t *testing.T) {
	// gitea.NewClient probes /api/v1/version on construction. If that
	// fails it returns (nil, err). We used to discard the error and store
	// the nil client, so the first real API call would dereference nil.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // connection refused from here on

	f := New(srv.URL, "", nil)

	_, err := f.Repos().Get(context.Background(), "owner", "repo")
	if err == nil {
		t.Fatal("expected error from unreachable host")
	}
}

func TestNewDoesNotProbeVersionEndpoint(t *testing.T) {
	// New is called at startup for the codeberg.org default registration
	// regardless of which forge the user is actually targeting. The version
	// probe is wasted latency in that case.
	var versionHits int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		versionHits++
		giteaVersionHandler(w, r)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	_ = New(srv.URL, "", nil)

	if versionHits != 0 {
		t.Errorf("New should not probe the version endpoint, got %d hits", versionHits)
	}
}

func TestGiteaGetRepo(t *testing.T) {
	created := time.Date(2021, 3, 15, 10, 0, 0, 0, time.UTC)
	updated := time.Date(2024, 5, 20, 8, 30, 0, 0, time.UTC)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/repos/testorg/testrepo", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"full_name":         "testorg/testrepo",
			"name":              "testrepo",
			"description":       "A Gitea repo",
			"website":           "https://testrepo.example.com",
			"html_url":          "https://codeberg.org/testorg/testrepo",
			"language":          "Python",
			"default_branch":    "develop",
			"fork":              true,
			"archived":          false,
			"private":           false,
			"mirror":            true,
			"original_url":      "https://github.com/upstream/testrepo",
			"size":              512,
			"stars_count":       30,
			"forks_count":       5,
			"open_issues_count": 2,
			"has_issues":        true,
			"has_pull_requests": true,
			"avatar_url":        "https://codeberg.org/repo-avatars/123",
			"created_at":        created.Format(time.RFC3339),
			"updated_at":        updated.Format(time.RFC3339),
			"owner": map[string]any{
				"login":      "testorg",
				"avatar_url": "https://codeberg.org/avatars/456",
			},
			"parent": map[string]any{
				"full_name": "upstream/testrepo",
			},
		})
	})
	mux.HandleFunc("GET /api/v1/repos/testorg/testrepo/topics", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"topics": []string{"python", "machine-learning"},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "test-token", nil)

	repo, err := f.Repos().Get(context.Background(), "testorg", "testrepo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "FullName", "testorg/testrepo", repo.FullName)
	assertEqual(t, "Owner", "testorg", repo.Owner)
	assertEqual(t, "Name", "testrepo", repo.Name)
	assertEqual(t, "Description", "A Gitea repo", repo.Description)
	assertEqual(t, "Homepage", "https://testrepo.example.com", repo.Homepage)
	assertEqual(t, "HTMLURL", "https://codeberg.org/testorg/testrepo", repo.HTMLURL)
	assertEqual(t, "Language", "Python", repo.Language)
	assertEqual(t, "DefaultBranch", "develop", repo.DefaultBranch)
	assertEqualBool(t, "Fork", true, repo.Fork)
	assertEqualBool(t, "Archived", false, repo.Archived)
	assertEqualBool(t, "Private", false, repo.Private)
	assertEqual(t, "MirrorURL", "https://github.com/upstream/testrepo", repo.MirrorURL)
	assertEqualInt(t, "Size", 512, repo.Size)
	assertEqualInt(t, "StargazersCount", 30, repo.StargazersCount)
	assertEqualInt(t, "ForksCount", 5, repo.ForksCount)
	assertEqualInt(t, "OpenIssuesCount", 2, repo.OpenIssuesCount)
	assertEqualBool(t, "HasIssues", true, repo.HasIssues)
	assertEqualBool(t, "PullRequestsEnabled", true, repo.PullRequestsEnabled)
	assertEqual(t, "SourceName", "upstream/testrepo", repo.SourceName)
	assertEqual(t, "LogoURL", "https://codeberg.org/repo-avatars/123", repo.LogoURL)
	assertSliceEqual(t, "Topics", []string{"python", "machine-learning"}, repo.Topics)
}

func TestGiteaGetRepoNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/repos/testorg/nonexistent", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "", nil)

	_, err := f.Repos().Get(context.Background(), "testorg", "nonexistent")
	if err != forge.ErrNotFound {
		t.Fatalf("expected forge.ErrNotFound, got %v", err)
	}
}

func TestGiteaListRepos(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/orgs/testorg/repos", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"full_name":      "testorg/repo-a",
				"name":           "repo-a",
				"html_url":       "https://codeberg.org/testorg/repo-a",
				"default_branch": "main",
				"fork":           false,
				"archived":       false,
				"private":        false,
				"stars_count":    10,
				"owner":          map[string]any{"login": "testorg"},
				"created_at":     time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
				"updated_at":     time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
			},
			{
				"full_name":      "testorg/repo-b",
				"name":           "repo-b",
				"html_url":       "https://codeberg.org/testorg/repo-b",
				"default_branch": "main",
				"fork":           true,
				"archived":       false,
				"private":        false,
				"stars_count":    5,
				"owner":          map[string]any{"login": "testorg"},
				"created_at":     time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
				"updated_at":     time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "test-token", nil)

	repos, err := f.Repos().List(context.Background(), "testorg", forge.ListRepoOpts{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}
	assertEqual(t, "repos[0].FullName", "testorg/repo-a", repos[0].FullName)
	assertEqual(t, "repos[1].FullName", "testorg/repo-b", repos[1].FullName)
}

func TestGiteaListReposPaginatesWhenServerClampsPageSize(t *testing.T) {
	const serverCap = 2
	total := 5

	pages := (total + serverCap - 1) / serverCap

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/orgs/testorg/repos", func(w http.ResponseWriter, r *http.Request) {
		page := 1
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)

		var links []string
		links = append(links, `<?page=1>; rel="first"`, fmt.Sprintf(`<?page=%d>; rel="last"`, pages))
		if page < pages {
			links = append(links, fmt.Sprintf(`<?page=%d>; rel="next"`, page+1))
		}
		if page > 1 {
			links = append(links, fmt.Sprintf(`<?page=%d>; rel="prev"`, page-1))
		}
		w.Header().Set("Link", strings.Join(links, ", "))

		start := (page - 1) * serverCap
		var out []map[string]any
		for i := start; i < start+serverCap && i < total; i++ {
			out = append(out, map[string]any{
				"full_name": fmt.Sprintf("testorg/repo-%d", i),
				"name":      fmt.Sprintf("repo-%d", i),
				"owner":     map[string]any{"login": "testorg"},
			})
		}
		_ = json.NewEncoder(w).Encode(out)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "", nil)
	repos, err := f.Repos().List(context.Background(), "testorg", forge.ListRepoOpts{PerPage: 100})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != total {
		t.Fatalf("expected %d repos across pages, got %d", total, len(repos))
	}
}

func TestGiteaListReposFallbackToUser(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/orgs/someuser/repos", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v1/users/someuser/repos", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"full_name":      "someuser/personal",
				"name":           "personal",
				"html_url":       "https://codeberg.org/someuser/personal",
				"default_branch": "main",
				"fork":           false,
				"archived":       false,
				"private":        false,
				"owner":          map[string]any{"login": "someuser"},
				"created_at":     time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
				"updated_at":     time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "", nil)

	repos, err := f.Repos().List(context.Background(), "someuser", forge.ListRepoOpts{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	assertEqual(t, "repos[0].FullName", "someuser/personal", repos[0].FullName)
}

func TestGiteaListTags(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/repos/testorg/testrepo/tags", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"name":   "v3.0.0",
				"id":     "sha-tag-1",
				"commit": map[string]string{"sha": "ccc333"},
			},
			{
				"name":   "v2.0.0",
				"id":     "sha-tag-2",
				"commit": map[string]string{"sha": "ddd444"},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "", nil)

	tags, err := f.Repos().ListTags(context.Background(), "testorg", "testrepo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("expected 2 tags, got %d", len(tags))
	}
	assertEqual(t, "Tag[0].Name", "v3.0.0", tags[0].Name)
	assertEqual(t, "Tag[0].Commit", "ccc333", tags[0].Commit)
	assertEqual(t, "Tag[1].Name", "v2.0.0", tags[1].Name)
	assertEqual(t, "Tag[1].Commit", "ddd444", tags[1].Commit)
}

func TestGiteaListReposStopsPaginatingAtLimit(t *testing.T) {
	var requests int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("GET /api/v1/orgs/testorg/repos", func(w http.ResponseWriter, r *http.Request) {
		requests++
		page := 1
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)

		w.Header().Set("Link", fmt.Sprintf(`<?page=1>; rel="first", <?page=%d>; rel="next"`, page+1))
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"full_name": fmt.Sprintf("testorg/repo-%d", page),
				"name":      fmt.Sprintf("repo-%d", page),
				"owner":     map[string]any{"login": "testorg"},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(srv.URL, "", nil)
	repos, err := f.Repos().List(context.Background(), "testorg", forge.ListRepoOpts{Limit: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	if requests != 1 {
		t.Fatalf("expected List to stop after 1 request once Limit was reached, got %d requests", requests)
	}
}

func TestGiteaCreateRepoMissingScopeHint(t *testing.T) {
	forbidden := func(scope string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": "token does not have at least one of required scope(s): [" + scope + "]",
			})
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
	mux.HandleFunc("POST /api/v1/user/repos", forbidden("write:user"))
	mux.HandleFunc("POST /api/v1/orgs/acme/repos", forbidden("write:organization"))
	// A 403 that isn't about scopes gets no hint.
	mux.HandleFunc("POST /api/v1/orgs/closed/repos", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "must be an organization owner"})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	f := New(srv.URL, "tok", nil)

	tests := []struct {
		owner    string
		want     string
		wantHint bool
	}{
		{owner: "", want: "write:user and write:repository", wantHint: true},
		{owner: "acme", want: "write:organization and write:repository", wantHint: true},
		{owner: "closed", want: "must be an organization owner"},
	}
	for _, tt := range tests {
		_, err := f.Repos().Create(context.Background(), forge.CreateRepoOpts{Name: "r", Owner: tt.owner})
		if err == nil {
			t.Fatalf("owner %q: expected an error", tt.owner)
		}
		msg := err.Error()
		if !strings.Contains(msg, "403 Forbidden") || !strings.Contains(msg, tt.want) {
			t.Errorf("owner %q: error %q should contain the status and %q", tt.owner, msg, tt.want)
		}
		if got := strings.Contains(msg, "\n"); got != tt.wantHint {
			t.Errorf("owner %q: hint present = %v, want %v in %q", tt.owner, got, tt.wantHint, msg)
		}
	}
}
