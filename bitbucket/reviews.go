package bitbucket

import (
	"context"
	"fmt"
	forge "github.com/git-pkgs/forge"
	"net/http"
	"slices"
)

type bitbucketReviewService struct {
	token      string
	httpClient *http.Client
}

func (f *bitbucketForge) Reviews() forge.ReviewService {
	return &bitbucketReviewService{token: f.token, httpClient: f.httpClient}
}

func (s *bitbucketReviewService) doJSON(ctx context.Context, method, url string, body any, v any) error {
	rs := &bitbucketRepoService{token: s.token, httpClient: s.httpClient}
	return rs.doJSON(ctx, method, url, body, v)
}

type bbParticipant struct {
	User     bbUser `json:"user"`
	Role     string `json:"role"`
	Approved bool   `json:"approved"`
}

type bbPRDetail struct {
	Participants []bbParticipant `json:"participants"`
}

func (s *bitbucketReviewService) List(ctx context.Context, owner, repo string, number int, opts forge.ListReviewOpts) ([]forge.Review, error) {
	url := fmt.Sprintf("%s/repositories/%s/%s/pullrequests/%d", bitbucketAPI, owner, repo, number)
	var bb bbPRDetail
	if err := s.doJSON(ctx, http.MethodGet, url, nil, &bb); err != nil {
		return nil, err
	}

	var reviews []forge.Review
	for _, p := range bb.Participants {
		if p.Role != "REVIEWER" {
			continue
		}
		state := forge.ReviewCommented
		if p.Approved {
			state = forge.ReviewApproved
		}
		reviews = append(reviews, forge.Review{
			State:  state,
			Author: convertBitbucketUser(p.User),
		})
	}

	return reviews, nil
}

func (s *bitbucketReviewService) Submit(ctx context.Context, owner, repo string, number int, opts forge.SubmitReviewOpts) (*forge.Review, error) {
	switch opts.State {
	case forge.ReviewApproved:
		url := fmt.Sprintf("%s/repositories/%s/%s/pullrequests/%d/approve", bitbucketAPI, owner, repo, number)
		if err := s.doJSON(ctx, http.MethodPost, url, nil, nil); err != nil {
			return nil, err
		}
		return &forge.Review{State: forge.ReviewApproved}, nil

	case forge.ReviewChangesRequested:
		return nil, fmt.Errorf("requesting changes: %w", forge.ErrNotSupported)

	default:
		// Post a comment as the review
		reqBody := map[string]any{
			"content": map[string]string{"raw": opts.Body},
		}
		url := fmt.Sprintf("%s/repositories/%s/%s/pullrequests/%d/comments", bitbucketAPI, owner, repo, number)
		if err := s.doJSON(ctx, http.MethodPost, url, reqBody, nil); err != nil {
			return nil, err
		}
		return &forge.Review{State: forge.ReviewCommented, Body: opts.Body}, nil
	}
}

func (s *bitbucketReviewService) RequestReviewers(ctx context.Context, owner, repo string, number int, users []string) error {
	// Bitbucket sets reviewers on the PR body. Get current PR, add reviewers, update.
	url := fmt.Sprintf("%s/repositories/%s/%s/pullrequests/%d", bitbucketAPI, owner, repo, number)
	var bb bbPullRequest
	if err := s.doJSON(ctx, http.MethodGet, url, nil, &bb); err != nil {
		return err
	}

	existing := make(map[string]bool)
	var reviewers []map[string]string
	for _, r := range bb.Reviewers {
		for _, name := range reviewerNames(r) {
			existing[name] = true
		}
		reviewers = append(reviewers, reviewerRef(r))
	}
	for _, u := range users {
		if !existing[u] {
			reviewers = append(reviewers, accountRef(u))
		}
	}

	body := map[string]any{"reviewers": reviewers}
	return s.doJSON(ctx, http.MethodPut, url, body, nil)
}

func (s *bitbucketReviewService) RemoveReviewers(ctx context.Context, owner, repo string, number int, users []string) error {
	url := fmt.Sprintf("%s/repositories/%s/%s/pullrequests/%d", bitbucketAPI, owner, repo, number)
	var bb bbPullRequest
	if err := s.doJSON(ctx, http.MethodGet, url, nil, &bb); err != nil {
		return err
	}

	removeSet := make(map[string]bool)
	for _, u := range users {
		removeSet[u] = true
	}

	var reviewers []map[string]string
	for _, r := range bb.Reviewers {
		if !slices.ContainsFunc(reviewerNames(r), func(name string) bool { return removeSet[name] }) {
			reviewers = append(reviewers, reviewerRef(r))
		}
	}

	body := map[string]any{"reviewers": reviewers}
	return s.doJSON(ctx, http.MethodPut, url, body, nil)
}

// reviewerNames lists the names a caller can give for a reviewer the pull
// request already has: the username where there is one, the nickname and the
// UUID.
func reviewerNames(r bbUser) []string {
	var names []string
	for _, name := range []string{r.Username, r.Nickname, r.UUID} {
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

// reviewerRef identifies a reviewer the pull request already has when the
// reviewer list is sent back. Bitbucket users have no username, so they are
// sent by UUID.
func reviewerRef(r bbUser) map[string]string {
	if r.UUID == "" {
		return map[string]string{"username": r.Username}
	}
	return map[string]string{"uuid": r.UUID}
}
