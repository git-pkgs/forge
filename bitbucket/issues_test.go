package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"testing"

	forge "github.com/git-pkgs/forge"
)

func TestBitbucketIssuesNotSupported(t *testing.T) {
	f, _ := newTestForge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusGone)
	}))
	s := f.Issues()
	ctx := context.Background()

	calls := map[string]func() error{
		"Get": func() error {
			_, err := s.Get(ctx, "atlassian", "stash", 1)
			return err
		},
		"List": func() error {
			_, err := s.List(ctx, "atlassian", "stash", forge.ListIssueOpts{State: "open"})
			return err
		},
		"Create": func() error {
			_, err := s.Create(ctx, "atlassian", "stash", forge.CreateIssueOpts{Title: "Bug"})
			return err
		},
		"Update": func() error {
			title := "Bug"
			_, err := s.Update(ctx, "atlassian", "stash", 1, forge.UpdateIssueOpts{Title: &title})
			return err
		},
		"Close":  func() error { return s.Close(ctx, "atlassian", "stash", 1) },
		"Reopen": func() error { return s.Reopen(ctx, "atlassian", "stash", 1) },
		"Delete": func() error { return s.Delete(ctx, "atlassian", "stash", 1) },
		"CreateComment": func() error {
			_, err := s.CreateComment(ctx, "atlassian", "stash", 1, "A comment")
			return err
		},
		"ListComments": func() error {
			_, err := s.ListComments(ctx, "atlassian", "stash", 1)
			return err
		},
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, forge.ErrNotSupported) {
			t.Errorf("%s: expected forge.ErrNotSupported, got %v", name, err)
		}
	}
}

func TestBitbucketIssueAndLabelListURLs(t *testing.T) {
	f := New("", nil)
	const repoURL = "https://bitbucket.org/atlassian/stash"
	assertEqual(t, "Issues().ListURL", repoURL, f.Issues().ListURL(repoURL))
	assertEqual(t, "Labels().ListURL", repoURL, f.Labels().ListURL(repoURL))
}
