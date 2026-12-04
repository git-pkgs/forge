package bitbucket

import (
	"context"

	forge "github.com/git-pkgs/forge"
)

// bitbucketIssueService reports every issue operation as unsupported.
// Bitbucket Cloud removed its issue tracker in August 2026, along with the
// API endpoints behind it, which now answer 410 Gone (CHANGE-3071).
type bitbucketIssueService struct{}

func (f *bitbucketForge) Issues() forge.IssueService {
	return &bitbucketIssueService{}
}

func (s *bitbucketIssueService) Get(_ context.Context, _, _ string, _ int) (*forge.Issue, error) {
	return nil, forge.ErrNotSupported
}

func (s *bitbucketIssueService) List(_ context.Context, _, _ string, _ forge.ListIssueOpts) ([]forge.Issue, error) {
	return nil, forge.ErrNotSupported
}

func (s *bitbucketIssueService) Create(_ context.Context, _, _ string, _ forge.CreateIssueOpts) (*forge.Issue, error) {
	return nil, forge.ErrNotSupported
}

func (s *bitbucketIssueService) Update(_ context.Context, _, _ string, _ int, _ forge.UpdateIssueOpts) (*forge.Issue, error) {
	return nil, forge.ErrNotSupported
}

func (s *bitbucketIssueService) Close(_ context.Context, _, _ string, _ int) error {
	return forge.ErrNotSupported
}

func (s *bitbucketIssueService) Reopen(_ context.Context, _, _ string, _ int) error {
	return forge.ErrNotSupported
}

func (s *bitbucketIssueService) Delete(_ context.Context, _, _ string, _ int) error {
	return forge.ErrNotSupported
}

func (s *bitbucketIssueService) CreateComment(_ context.Context, _, _ string, _ int, _ string) (*forge.Comment, error) {
	return nil, forge.ErrNotSupported
}

func (s *bitbucketIssueService) ListComments(_ context.Context, _, _ string, _ int) ([]forge.Comment, error) {
	return nil, forge.ErrNotSupported
}

// ListURL returns the repository page, since the issue pages are gone too.
func (s *bitbucketIssueService) ListURL(repoHTMLURL string) string {
	return repoHTMLURL
}
