package gitea

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	forge "github.com/git-pkgs/forge"
)

func TestGiteaMergePR(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
		is     error
	}{
		{name: "merged", status: http.StatusOK},
		{name: "refused", status: http.StatusMethodNotAllowed, body: `{"message":"Does not have enough approvals"}`,
			want: "merge pull request: 405 Method Not Allowed: Does not have enough approvals"},
		{name: "conflict without a message", status: http.StatusConflict, body: `{"Style":"merge"}`,
			want: "merge pull request: 409 Conflict"},
		{name: "forbidden", status: http.StatusForbidden, body: `{"message":"no"}`,
			want: "merge pull request: 403 Forbidden: no", is: forge.ErrUnauthorized},
		{name: "missing", status: http.StatusNotFound, want: "not found", is: forge.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got map[string]any
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/v1/repos/octocat/hello-world/pulls/7/merge", func(w http.ResponseWriter, r *http.Request) {
				assertEqual(t, "Authorization", "token secret", r.Header.Get("Authorization"))
				assertEqual(t, "Content-Type", "application/json", r.Header.Get("Content-Type"))
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			err := New(srv.URL, "secret", nil).PullRequests().Merge(context.Background(), "octocat", "hello-world", 7,
				forge.MergePROpts{Method: "squash", Title: "title", Message: "message", Delete: true})
			assertRequestError(t, err, tt.want, tt.is)
			if got["Do"] != "squash" || got["MergeTitleField"] != "title" || got["MergeMessageField"] != "message" || got["delete_branch_after_merge"] != true {
				t.Errorf("unexpected request body: %v", got)
			}
		})
	}
}

func TestGiteaDeleteBranch(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
		is     error
	}{
		{name: "deleted", status: http.StatusNoContent},
		{name: "protected", status: http.StatusForbidden, body: `{"message":"branch protected"}`,
			want: "delete branch: 403 Forbidden: branch protected", is: forge.ErrUnauthorized},
		{name: "missing", status: http.StatusNotFound, want: "not found", is: forge.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertEqual(t, "method", http.MethodDelete, r.Method)
				assertEqual(t, "path", "/api/v1/repos/octocat/hello-world/branches/feat/a%23b", r.URL.EscapedPath())
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			err := New(srv.URL, "", nil).Branches().Delete(context.Background(), "octocat", "hello-world", "feat/a#b")
			assertRequestError(t, err, tt.want, tt.is)
		})
	}
}

func TestGiteaDeleteBranchRejectsDotSegments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %s", r.URL)
	}))
	defer srv.Close()

	err := New(srv.URL, "", nil).Branches().Delete(context.Background(), "octocat", "hello-world", "../..")
	if err == nil || !strings.Contains(err.Error(), "invalid path segment") {
		t.Errorf("want an invalid path segment error, got %v", err)
	}
}

func assertRequestError(t *testing.T, err error, want string, is error) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("want error %q, got none", want)
	}
	assertEqual(t, "error", want, err.Error())
	if is != nil && !errors.Is(err, is) {
		t.Errorf("error %v does not match %v", err, is)
	}
}
