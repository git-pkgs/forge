package bitbucket

import (
	"context"
	"encoding/json"
	"fmt"
	forge "github.com/git-pkgs/forge"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBitbucketGetRepo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/atlassian/stash-example-plugin", func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-bb-token" {
			t.Errorf("expected Bearer token, got %q", auth)
		}
		_ = json.NewEncoder(w).Encode(bbRepository{
			Slug:        "stash-example-plugin",
			Name:        "stash-example-plugin",
			FullName:    "atlassian/stash-example-plugin",
			Description: "An example Bitbucket plugin",
			Website:     "https://example.atlassian.com",
			Language:    "java",
			IsPrivate:   false,
			Size:        256,
			HasIssues:   true,
			MainBranch: &struct {
				Name string `json:"name"`
			}{Name: "master"},
			Parent: &struct {
				FullName string `json:"full_name"`
			}{FullName: "original/stash-example-plugin"},
			Links: struct {
				HTML struct {
					Href string `json:"href"`
				} `json:"html"`
				Avatar struct {
					Href string `json:"href"`
				} `json:"avatar"`
				Clone []bbCloneLink `json:"clone"`
			}{
				HTML: struct {
					Href string `json:"href"`
				}{Href: "https://bitbucket.org/atlassian/stash-example-plugin"},
				Avatar: struct {
					Href string `json:"href"`
				}{Href: "https://bitbucket.org/atlassian/stash-example-plugin/avatar"},
			},
			CreatedOn: "2013-10-01T18:35:13.270530+00:00",
			UpdatedOn: "2024-01-15T09:22:00.000000+00:00",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	origAPI := bitbucketAPI
	defer func() { setBitbucketAPI(origAPI) }()
	setBitbucketAPI(srv.URL + "/2.0")

	f := New("test-bb-token", nil)

	repo, err := f.Repos().Get(context.Background(), "atlassian", "stash-example-plugin")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "FullName", "atlassian/stash-example-plugin", repo.FullName)
	assertEqual(t, "Owner", "atlassian", repo.Owner)
	assertEqual(t, "Name", "stash-example-plugin", repo.Name)
	assertEqual(t, "Description", "An example Bitbucket plugin", repo.Description)
	assertEqual(t, "Homepage", "https://example.atlassian.com", repo.Homepage)
	assertEqual(t, "HTMLURL", "https://bitbucket.org/atlassian/stash-example-plugin", repo.HTMLURL)
	assertEqual(t, "Language", "java", repo.Language)
	assertEqual(t, "DefaultBranch", "master", repo.DefaultBranch)
	assertEqualBool(t, "Private", false, repo.Private)
	assertEqualBool(t, "Fork", true, repo.Fork)
	assertEqual(t, "SourceName", "original/stash-example-plugin", repo.SourceName)
	assertEqual(t, "LogoURL", "https://bitbucket.org/atlassian/stash-example-plugin/avatar", repo.LogoURL)
	assertEqualInt(t, "Size", 256, repo.Size)
	assertEqualBool(t, "HasIssues", true, repo.HasIssues)
}

func TestBitbucketRepoOwnerIsWorkspace(t *testing.T) {
	tests := []struct {
		name  string
		owner map[string]any
	}{
		{
			name:  "team with a different username",
			owner: map[string]any{"type": "team", "username": "tutorials-team", "display_name": "tutorials account"},
		},
		{
			name:  "user without a username",
			owner: userJSON("tkane", "Tom Kane", "{6a46573a-ae20-4499-b05d-f37574f3ba52}"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /2.0/repositories/tutorials/markdowndemo", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"slug":      "markdowndemo",
					"full_name": "tutorials/markdowndemo",
					"owner":     tt.owner,
					"workspace": map[string]any{"type": "workspace", "slug": "tutorials"},
				})
			})
			f, _ := newTestForge(t, mux)

			repo, err := f.Repos().Get(context.Background(), "tutorials", "markdowndemo")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertEqual(t, "Owner", "tutorials", repo.Owner)
			assertEqual(t, "Name", "markdowndemo", repo.Name)
		})
	}
}

func TestBitbucketGetRepoNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/atlassian/nonexistent", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	origAPI := bitbucketAPI
	defer func() { setBitbucketAPI(origAPI) }()
	setBitbucketAPI(srv.URL + "/2.0")

	f := New("", nil)

	_, err := f.Repos().Get(context.Background(), "atlassian", "nonexistent")
	if err != forge.ErrNotFound {
		t.Fatalf("expected forge.ErrNotFound, got %v", err)
	}
}

func TestBitbucketListRepos(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/atlassian", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []bbRepository{
				{
					Slug:     "repo-a",
					FullName: "atlassian/repo-a",
					Language: "java",
				},
				{
					Slug:     "repo-b",
					FullName: "atlassian/repo-b",
					Language: "python",
				},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	origAPI := bitbucketAPI
	defer func() { setBitbucketAPI(origAPI) }()
	setBitbucketAPI(srv.URL + "/2.0")

	f := New("test-token", nil)

	repos, err := f.Repos().List(context.Background(), "atlassian", forge.ListRepoOpts{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}
	assertEqual(t, "repos[0].FullName", "atlassian/repo-a", repos[0].FullName)
	assertEqual(t, "repos[1].FullName", "atlassian/repo-b", repos[1].FullName)
}

func TestBitbucketListReposNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/nonexistent", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	origAPI := bitbucketAPI
	defer func() { setBitbucketAPI(origAPI) }()
	setBitbucketAPI(srv.URL + "/2.0")

	f := New("", nil)

	_, err := f.Repos().List(context.Background(), "nonexistent", forge.ListRepoOpts{})
	if err != forge.ErrOwnerNotFound {
		t.Fatalf("expected forge.ErrOwnerNotFound, got %v", err)
	}
}

func TestBitbucketListTags(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/atlassian/myrepo/refs/tags", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(bbTagsResponse{
			Values: []bbTag{
				{Name: "v1.0.0", Target: struct {
					Hash string `json:"hash"`
				}{Hash: "eee555"}},
				{Name: "v0.1.0", Target: struct {
					Hash string `json:"hash"`
				}{Hash: "fff666"}},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	origAPI := bitbucketAPI
	defer func() { setBitbucketAPI(origAPI) }()
	setBitbucketAPI(srv.URL + "/2.0")

	f := New("", nil)

	tags, err := f.Repos().ListTags(context.Background(), "atlassian", "myrepo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("expected 2 tags, got %d", len(tags))
	}
	assertEqual(t, "Tag[0].Name", "v1.0.0", tags[0].Name)
	assertEqual(t, "Tag[0].Commit", "eee555", tags[0].Commit)
	assertEqual(t, "Tag[1].Name", "v0.1.0", tags[1].Name)
	assertEqual(t, "Tag[1].Commit", "fff666", tags[1].Commit)
}

func TestBitbucketListReposStopsPaginatingAtLimit(t *testing.T) {
	var requests int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/atlassian", func(w http.ResponseWriter, r *http.Request) {
		requests++
		n := requests
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []bbRepository{
				{
					Slug:     "repo",
					FullName: "atlassian/repo",
				},
			},
			// Always advertise a next page so the test fails loudly if the
			// implementation keeps following it past the requested limit.
			"next": fmt.Sprintf("%s?page=%d", r.URL.Path, n+1),
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	origAPI := bitbucketAPI
	defer func() { setBitbucketAPI(origAPI) }()
	setBitbucketAPI(srv.URL + "/2.0")

	f := New("test-token", nil)

	repos, err := f.Repos().List(context.Background(), "atlassian", forge.ListRepoOpts{Limit: 1})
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
