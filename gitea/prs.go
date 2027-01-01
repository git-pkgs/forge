package gitea

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	forge "github.com/git-pkgs/forge"

	"code.gitea.io/sdk/gitea"
)

type giteaPRService struct {
	client *gitea.Client
	forge  *giteaForge
}

func (*giteaPRService) SupportsQualifiedPRHeads() bool { return true }

func (f *giteaForge) PullRequests() forge.PullRequestService {
	return &giteaPRService{client: f.client, forge: f}
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func convertGiteaPR(pr *gitea.PullRequest) forge.PullRequest {
	result := forge.PullRequest{
		Number:       int(pr.Index),
		Title:        pr.Title,
		Body:         pr.Body,
		Draft:        pr.Draft,
		Mergeable:    pr.Mergeable,
		Merged:       pr.HasMerged,
		Additions:    derefInt(pr.Additions),
		Deletions:    derefInt(pr.Deletions),
		ChangedFiles: derefInt(pr.ChangedFiles),
		HTMLURL:      pr.HTMLURL,
		DiffURL:      pr.DiffURL,
	}

	switch {
	case pr.HasMerged:
		result.State = forge.PRStatusMerged
	case pr.State == gitea.StateClosed:
		result.State = forge.PRStatusClosed
	default:
		result.State = forge.PRStatusOpen
	}

	var baseRepoID int64
	if pr.Base != nil {
		result.Base = forge.PRBranch{
			Ref: pr.Base.Ref,
			SHA: pr.Base.Sha,
		}
		baseRepoID = pr.Base.RepoID
	}
	if pr.Head != nil {
		result.Head = forge.PRBranch{
			// Ref is the head branch name when one exists, but Gitea/Forgejo
			// fall back to a refs/pull/<n>/head ref when there is no head
			// branch: AGit-flow PRs (pushed to refs/for/*, never branched) or
			// PRs whose branch was deleted. Callers must tolerate a full ref.
			Ref: pr.Head.Ref,
			SHA: pr.Head.Sha,
		}
		if pr.Head.RepoID != baseRepoID && pr.Head.Repository != nil && pr.Head.Repository.Owner != nil {
			result.Head.Fork = &forge.ForkInfo{
				Owner:    pr.Head.Repository.Owner.UserName,
				Name:     pr.Head.Repository.Name,
				CloneURL: pr.Head.Repository.CloneURL,
				SSHURL:   pr.Head.Repository.SSHURL,
			}
		}
	}

	if pr.Poster != nil {
		result.Author = forge.User{
			Login:     pr.Poster.UserName,
			AvatarURL: pr.Poster.AvatarURL,
		}
	}

	for _, a := range pr.Assignees {
		result.Assignees = append(result.Assignees, forge.User{
			Login:     a.UserName,
			AvatarURL: a.AvatarURL,
		})
	}

	for _, l := range pr.Labels {
		result.Labels = append(result.Labels, forge.Label{
			Name:        l.Name,
			Color:       l.Color,
			Description: l.Description,
		})
	}

	if pr.Milestone != nil {
		result.Milestone = &forge.Milestone{
			Title:       pr.Milestone.Title,
			Number:      int(pr.Milestone.ID),
			Description: pr.Milestone.Description,
			State:       string(pr.Milestone.State),
		}
	}

	if pr.MergedBy != nil {
		result.MergedBy = &forge.User{
			Login:     pr.MergedBy.UserName,
			AvatarURL: pr.MergedBy.AvatarURL,
		}
	}

	if pr.Created != nil && !pr.Created.IsZero() {
		result.CreatedAt = *pr.Created
	}
	if pr.Updated != nil && !pr.Updated.IsZero() {
		result.UpdatedAt = *pr.Updated
	}
	if pr.Merged != nil && !pr.Merged.IsZero() {
		result.MergedAt = pr.Merged
	}
	if pr.Closed != nil && !pr.Closed.IsZero() {
		result.ClosedAt = pr.Closed
	}

	return result
}

func (s *giteaPRService) Get(ctx context.Context, owner, repo string, number int) (*forge.PullRequest, error) {
	pr, resp, err := s.client.GetPullRequest(owner, repo, int64(number))
	if err != nil {
		return nil, wrapErr("get pull request", resp, err)
	}
	result := convertGiteaPR(pr)
	return &result, nil
}

// splitHeadFilter splits a --head filter value of the form "owner:branch" or
// "branch" into its owner and branch parts. Git ref names cannot contain ":",
// so the first colon is a safe separator.
func splitHeadFilter(head string) (owner, branch string) {
	if o, b, ok := strings.Cut(head, ":"); ok {
		return o, b
	}
	return "", head
}

// headMatches reports whether pr satisfies a --head filter value. The
// Gitea/Forgejo list-pull-requests API exposes no head filter and the SDK
// does not send one (https://github.com/git-pkgs/forge/issues/111), so this
// runs client-side with GitHub-compatible semantics: an unqualified value
// matches the head branch name, while a qualified "owner:branch" value also
// requires the head repository owner to match. A head that lives in the same
// repository carries no fork info, so it matches when the qualifier names the
// base repository owner instead.
func headMatches(pr forge.PullRequest, baseOwner, head string) bool {
	headOwner, branch := splitHeadFilter(head)
	if branch == "" || pr.Head.Ref != branch {
		return false
	}
	if headOwner == "" {
		return true
	}
	if pr.Head.Fork != nil {
		return strings.EqualFold(pr.Head.Fork.Owner, headOwner)
	}
	return strings.EqualFold(baseOwner, headOwner)
}

func (s *giteaPRService) List(ctx context.Context, owner, repo string, opts forge.ListPROpts) ([]forge.PullRequest, error) {
	perPage := pageSize(opts.PerPage)
	page := opts.Page
	if page <= 0 {
		page = 1
	}

	gOpts := gitea.ListPullRequestsOptions{
		ListOptions: gitea.ListOptions{Page: page, PageSize: perPage},
	}

	switch opts.State {
	case stateOpen:
		gOpts.State = gitea.StateOpen
	case stateClosed:
		gOpts.State = gitea.StateClosed
	case stateAll:
		gOpts.State = gitea.StateAll
	default:
		gOpts.State = gitea.StateOpen
	}

	if opts.Sort != "" {
		gOpts.Sort = opts.Sort
	}

	var all []forge.PullRequest
	for {
		prs, resp, err := s.client.ListRepoPullRequests(owner, repo, gOpts)
		if err != nil {
			return nil, wrapErr("list pull requests", resp, err)
		}
		for _, pr := range prs {
			converted := convertGiteaPR(pr)
			// The Gitea/Forgejo API has no server-side head filter, so
			// --head is applied client-side (git-pkgs/forge#111). The limit
			// is enforced on filtered results, so filtered-out PRs never
			// consume it.
			if opts.Head != "" && !headMatches(converted, owner, opts.Head) {
				continue
			}
			all = append(all, converted)
		}
		if lastPage(resp, len(prs), perPage) || (opts.Limit > 0 && len(all) >= opts.Limit) {
			break
		}
		gOpts.Page++
	}

	if opts.Limit > 0 && len(all) > opts.Limit {
		all = all[:opts.Limit]
	}

	return all, nil
}

// draftTitle marks title as a draft. Gitea and Forgejo have no draft option
// and instead treat a pull request as a draft if its title starts with one of
// the server's work-in-progress prefixes, which are these two by default.
func draftTitle(title string) string {
	upper := strings.ToUpper(title)
	if strings.HasPrefix(upper, "WIP:") || strings.HasPrefix(upper, "[WIP]") {
		return title
	}
	return "WIP: " + title
}

func (s *giteaPRService) Create(ctx context.Context, owner, repo string, opts forge.CreatePROpts) (*forge.PullRequest, error) {
	gOpts := gitea.CreatePullRequestOption{
		Title: opts.Title,
		Body:  opts.Body,
		Head:  opts.Head,
		Base:  opts.Base,
	}
	if opts.Draft {
		gOpts.Title = draftTitle(opts.Title)
	}
	if len(opts.Assignees) > 0 {
		gOpts.Assignees = opts.Assignees
	}
	if len(opts.Labels) > 0 {
		ids, err := resolveLabelIDs(s.client, owner, repo, opts.Labels)
		if err != nil {
			return nil, fmt.Errorf("resolving labels: %w", err)
		}
		gOpts.Labels = ids
	}
	if opts.Milestone != "" {
		id, err := resolveMilestoneID(ctx, s.client, owner, repo, opts.Milestone)
		if err != nil {
			return nil, fmt.Errorf("resolving milestone: %w", err)
		}
		gOpts.Milestone = id
	}

	pr, resp, err := s.client.CreatePullRequest(owner, repo, gOpts)
	if err != nil {
		return nil, wrapErr("create pull request", resp, err)
	}
	// Forgejo ignores reviewers in the create request.
	if len(opts.Reviewers) > 0 {
		resp, err := s.client.CreateReviewRequests(owner, repo, pr.Index, gitea.PullReviewRequestOptions{
			Reviewers: opts.Reviewers,
		})
		if err != nil {
			return nil, fmt.Errorf("created %s but failed to add reviewers: %w", pr.HTMLURL, wrapErr("request reviewers", resp, err))
		}
	}
	result := convertGiteaPR(pr)
	return &result, nil
}

func (s *giteaPRService) Update(ctx context.Context, owner, repo string, number int, opts forge.UpdatePROpts) (*forge.PullRequest, error) {
	gOpts := gitea.EditPullRequestOption{}
	changed := false

	if opts.Title != nil {
		gOpts.Title = *opts.Title
		changed = true
	}
	if opts.Body != nil {
		gOpts.Body = opts.Body
		changed = true
	}
	if opts.Base != nil {
		gOpts.Base = *opts.Base
		changed = true
	}
	if opts.Assignees != nil {
		gOpts.Assignees = opts.Assignees
		changed = true
	}

	if !changed {
		return s.Get(ctx, owner, repo, number)
	}

	pr, resp, err := s.client.EditPullRequest(owner, repo, int64(number), gOpts)
	if err != nil {
		return nil, wrapErr("update pull request", resp, err)
	}
	result := convertGiteaPR(pr)
	return &result, nil
}

func (s *giteaPRService) Close(ctx context.Context, owner, repo string, number int) error {
	closed := gitea.StateClosed
	gOpts := gitea.EditPullRequestOption{
		State: &closed,
	}
	_, resp, err := s.client.EditPullRequest(owner, repo, int64(number), gOpts)
	if err != nil {
		return wrapErr("close pull request", resp, err)
	}
	return nil
}

func (s *giteaPRService) Reopen(ctx context.Context, owner, repo string, number int) error {
	open := gitea.StateOpen
	gOpts := gitea.EditPullRequestOption{
		State: &open,
	}
	_, resp, err := s.client.EditPullRequest(owner, repo, int64(number), gOpts)
	if err != nil {
		return wrapErr("reopen pull request", resp, err)
	}
	return nil
}

func (s *giteaPRService) Merge(ctx context.Context, owner, repo string, number int, opts forge.MergePROpts) error {
	gOpts := gitea.MergePullRequestOption{
		Style:   gitea.MergeStyle(opts.Method),
		Message: opts.Message,
		Title:   opts.Title,
	}
	if gOpts.Style == "" {
		gOpts.Style = gitea.MergeStyleMerge
	}
	if opts.Delete {
		gOpts.DeleteBranchAfterMerge = gitea.OptionalBool(true)
	}

	return s.forge.send(ctx, "merge pull request", http.MethodPost, gOpts,
		"repos", owner, repo, "pulls", strconv.Itoa(number), "merge")
}

func (s *giteaPRService) Diff(ctx context.Context, owner, repo string, number int) (string, error) {
	raw, resp, err := s.client.GetPullRequestDiff(owner, repo, int64(number), gitea.PullRequestDiffOptions{})
	if err != nil {
		return "", wrapErr("get pull request diff", resp, err)
	}
	return string(raw), nil
}

func (s *giteaPRService) CreateComment(ctx context.Context, owner, repo string, number int, body string) (*forge.Comment, error) {
	c, resp, err := s.client.CreateIssueComment(owner, repo, int64(number), gitea.CreateIssueCommentOption{
		Body: body,
	})
	if err != nil {
		return nil, wrapErr("create pull request comment", resp, err)
	}
	result := convertGiteaComment(c)
	return &result, nil
}

func (s *giteaPRService) ListComments(ctx context.Context, owner, repo string, number int) ([]forge.Comment, error) {
	var all []forge.Comment
	page := 1
	for {
		comments, resp, err := s.client.ListIssueComments(owner, repo, int64(number), gitea.ListIssueCommentOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: defaultPageSize},
		})
		if err != nil {
			return nil, wrapErr("list pull request comments", resp, err)
		}
		for _, c := range comments {
			all = append(all, convertGiteaComment(c))
		}
		if len(comments) < defaultPageSize {
			break
		}
		page++
	}
	return all, nil
}

func (s *giteaPRService) ListURL(repoHTMLURL string) string {
	return repoHTMLURL + "/pulls"
}
