package gitea

import (
	"context"
	"fmt"
	forge "github.com/git-pkgs/forge"
	"net/http"
	"strings"

	"code.gitea.io/sdk/gitea"
)

type giteaForge struct {
	client     *gitea.Client
	baseURL    string
	token      string
	httpClient *http.Client
}

// New creates a Gitea/Forgejo forge backend.
func New(baseURL, token string, hc *http.Client) forge.Forge {
	// SetGiteaVersion("") skips the SDK's /api/v1/version probe. Without
	// it gitea.NewClient hits the network on construction and returns
	// (nil, err) if the host is unreachable. Since this constructor is
	// called at startup for the default codeberg.org registration whether
	// or not the user is targeting Gitea, the probe is wasted latency at
	// best and a stored nil client at worst.
	opts := []gitea.ClientOption{gitea.SetGiteaVersion("")}
	if token != "" {
		opts = append(opts, gitea.SetToken(token))
	}
	if hc != nil {
		opts = append(opts, gitea.SetHTTPClient(hc))
	}
	c, _ := gitea.NewClient(baseURL, opts...)
	return &giteaForge{client: c, baseURL: baseURL, token: token, httpClient: hc}
}

func (f *giteaForge) APIBaseURL() string {
	return strings.TrimRight(f.baseURL, "/") + "/api/v1"
}

type giteaRepoService struct {
	client *gitea.Client
}

func (f *giteaForge) Repos() forge.RepoService {
	return &giteaRepoService{client: f.client}
}

func convertGiteaRepo(r *gitea.Repository) forge.Repository {
	result := forge.Repository{
		FullName:            r.FullName,
		Owner:               r.Owner.UserName,
		Name:                r.Name,
		Description:         r.Description,
		Homepage:            r.Website,
		HTMLURL:             r.HTMLURL,
		CloneURL:            r.CloneURL,
		SSHURL:              r.SSHURL,
		Language:            r.Language,
		DefaultBranch:       r.DefaultBranch,
		Fork:                r.Fork,
		Archived:            r.Archived,
		Private:             r.Private,
		Size:                int(r.Size),
		StargazersCount:     r.Stars,
		ForksCount:          r.Forks,
		OpenIssuesCount:     r.OpenIssues,
		HasIssues:           r.HasIssues,
		PullRequestsEnabled: r.HasPullRequests,
		LogoURL:             r.AvatarURL,
		CreatedAt:           r.Created,
		UpdatedAt:           r.Updated,
	}

	if r.Mirror {
		result.MirrorURL = r.OriginalURL
	}

	if r.Parent != nil {
		result.SourceName = r.Parent.FullName
	}

	return result
}

func (s *giteaRepoService) Get(ctx context.Context, owner, repo string) (*forge.Repository, error) {
	r, resp, err := s.client.GetRepo(owner, repo)
	if err != nil {
		return nil, wrapErr("get repo", resp, err)
	}

	result := convertGiteaRepo(r)

	// Fetch topics separately (not included in main repo response)
	topics, _, topicErr := s.client.ListRepoTopics(owner, repo, gitea.ListRepoTopicsOptions{})
	if topicErr == nil {
		result.Topics = topics
	}

	return &result, nil
}

func (s *giteaRepoService) List(ctx context.Context, owner string, opts forge.ListRepoOpts) ([]forge.Repository, error) {
	perPage := pageSize(opts.PerPage)
	if opts.Limit > 0 && opts.Limit < perPage {
		perPage = pageSize(opts.Limit)
	}

	// Try org endpoint first, fall back to user on 404.
	repos, err := s.listOrgRepos(ctx, owner, perPage, opts)
	if err != nil {
		repos, err = s.listUserRepos(ctx, owner, perPage, opts)
		if err != nil {
			return nil, err
		}
	}

	return forge.CapRepos(forge.FilterRepos(repos, opts), opts), nil
}

func (s *giteaRepoService) listOrgRepos(_ context.Context, owner string, perPage int, opts forge.ListRepoOpts) ([]forge.Repository, error) {
	var all []forge.Repository
	matched := 0
	page := 1
	for {
		gRepos, resp, err := s.client.ListOrgRepos(owner, gitea.ListOrgReposOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: perPage},
		})
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusNotFound {
				return nil, forge.ErrOwnerNotFound
			}
			return nil, wrapErr("list org repos", resp, err)
		}
		for _, r := range gRepos {
			repo := convertGiteaRepo(r)
			all = append(all, repo)
			if forge.RepoMatchesFilters(repo, opts) {
				matched++
			}
		}
		if opts.Limit > 0 && matched >= opts.Limit {
			break
		}
		if lastPage(resp, len(gRepos), perPage) {
			break
		}
		page++
	}
	return all, nil
}

func (s *giteaRepoService) listUserRepos(_ context.Context, owner string, perPage int, opts forge.ListRepoOpts) ([]forge.Repository, error) {
	var all []forge.Repository
	matched := 0
	page := 1
	for {
		gRepos, resp, err := s.client.ListUserRepos(owner, gitea.ListReposOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: perPage},
		})
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusNotFound {
				return nil, forge.ErrOwnerNotFound
			}
			return nil, wrapErr("list user repos", resp, err)
		}
		for _, r := range gRepos {
			repo := convertGiteaRepo(r)
			all = append(all, repo)
			if forge.RepoMatchesFilters(repo, opts) {
				matched++
			}
		}
		if opts.Limit > 0 && matched >= opts.Limit {
			break
		}
		if lastPage(resp, len(gRepos), perPage) {
			break
		}
		page++
	}
	return all, nil
}

// createScopeHint explains a missing-scope 403 from repository creation.
// Gitea and Forgejo scope tokens by API route group, and a personal
// repository is created through /user/repos, so it needs write:user on top
// of write:repository. The server only names the missing scope, which reads
// as though the token were being asked to modify the user.
func createScopeHint(owner string, resp *gitea.Response, err error) error {
	if resp == nil || resp.StatusCode != http.StatusForbidden || !strings.Contains(err.Error(), "required scope") {
		return err
	}
	if owner != "" {
		return fmt.Errorf("%w\ncreating a repository in an organization needs a token with the write:organization and write:repository scopes", err)
	}
	return fmt.Errorf("%w\ncreating a repository in your own account goes through the user API, so the token needs the write:user and write:repository scopes; creating it in an organization needs write:organization and write:repository instead", err)
}

func (s *giteaRepoService) Create(ctx context.Context, opts forge.CreateRepoOpts) (*forge.Repository, error) {
	gOpts := gitea.CreateRepoOption{
		Name:        opts.Name,
		Description: opts.Description,
		AutoInit:    opts.Init || opts.Readme,
	}

	switch opts.Visibility {
	case forge.VisibilityPrivate:
		gOpts.Private = true
	case forge.VisibilityPublic:
		gOpts.Private = false
	}

	if opts.DefaultBranch != "" {
		gOpts.DefaultBranch = opts.DefaultBranch
	}
	if opts.Gitignore != "" {
		gOpts.Gitignores = opts.Gitignore
	}
	if opts.License != "" {
		gOpts.License = opts.License
	}
	if opts.Readme {
		gOpts.Readme = "Default"
	}

	var (
		r    *gitea.Repository
		resp *gitea.Response
		err  error
	)

	if opts.Owner != "" {
		r, resp, err = s.client.CreateOrgRepo(opts.Owner, gOpts)
	} else {
		r, resp, err = s.client.CreateRepo(gOpts)
	}

	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, forge.ErrOwnerNotFound
		}
		return nil, createScopeHint(opts.Owner, resp, wrapErr("create repo", resp, err))
	}

	result := convertGiteaRepo(r)
	return &result, nil
}

func (s *giteaRepoService) Edit(ctx context.Context, owner, repo string, opts forge.EditRepoOpts) (*forge.Repository, error) {
	gOpts := gitea.EditRepoOption{}
	changed := false

	if opts.Description != nil {
		gOpts.Description = opts.Description
		changed = true
	}
	if opts.Homepage != nil {
		gOpts.Website = opts.Homepage
		changed = true
	}
	if opts.DefaultBranch != nil {
		gOpts.DefaultBranch = opts.DefaultBranch
		changed = true
	}
	if opts.HasIssues != nil {
		gOpts.HasIssues = opts.HasIssues
		changed = true
	}
	if opts.HasPRs != nil {
		gOpts.HasPullRequests = opts.HasPRs
		changed = true
	}

	switch opts.Visibility {
	case forge.VisibilityPrivate:
		gOpts.Private = boolPtr(true)
		changed = true
	case forge.VisibilityPublic:
		gOpts.Private = boolPtr(false)
		changed = true
	}

	if !changed {
		return s.Get(ctx, owner, repo)
	}

	r, resp, err := s.client.EditRepo(owner, repo, gOpts)
	if err != nil {
		return nil, wrapErr("edit repo", resp, err)
	}

	result := convertGiteaRepo(r)
	return &result, nil
}

func (s *giteaRepoService) Delete(ctx context.Context, owner, repo string) error {
	resp, err := s.client.DeleteRepo(owner, repo)
	if err != nil {
		return wrapErr("delete repo", resp, err)
	}
	return nil
}

func (s *giteaRepoService) Fork(ctx context.Context, owner, repo string, opts forge.ForkRepoOpts) (*forge.Repository, error) {
	gOpts := gitea.CreateForkOption{}
	if opts.Owner != "" {
		o := opts.Owner
		gOpts.Organization = &o
	}
	if opts.Name != "" {
		n := opts.Name
		gOpts.Name = &n
	}

	r, resp, err := s.client.CreateFork(owner, repo, gOpts)
	if err != nil {
		return nil, wrapErr("fork repo", resp, err)
	}

	result := convertGiteaRepo(r)
	return &result, nil
}

func (s *giteaRepoService) ListForks(ctx context.Context, owner, repo string, opts forge.ListForksOpts) ([]forge.Repository, error) {
	perPage := pageSize(opts.PerPage)
	page := opts.Page
	if page <= 0 {
		page = 1
	}

	var all []forge.Repository
	for {
		forks, resp, err := s.client.ListForks(owner, repo, gitea.ListForksOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: perPage},
		})
		if err != nil {
			return nil, wrapErr("list forks", resp, err)
		}
		for _, r := range forks {
			all = append(all, convertGiteaRepo(r))
		}
		if lastPage(resp, len(forks), perPage) || (opts.Limit > 0 && len(all) >= opts.Limit) {
			break
		}
		page++
	}

	if opts.Limit > 0 && len(all) > opts.Limit {
		all = all[:opts.Limit]
	}

	return all, nil
}

func (s *giteaRepoService) ListTags(ctx context.Context, owner, repo string) ([]forge.Tag, error) {
	var allTags []forge.Tag
	page := 1
	for {
		tags, resp, err := s.client.ListRepoTags(owner, repo, gitea.ListRepoTagsOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: defaultPageSize},
		})
		if err != nil {
			return nil, wrapErr("list tags", resp, err)
		}
		for _, t := range tags {
			tag := forge.Tag{Name: t.Name}
			if t.Commit != nil {
				tag.Commit = t.Commit.SHA
			}
			allTags = append(allTags, tag)
		}
		if len(tags) < defaultPageSize {
			break
		}
		page++
	}
	return allTags, nil
}

func (s *giteaRepoService) ListContributors(ctx context.Context, owner, repo string) ([]forge.Contributor, error) {
	return nil, forge.ErrNotSupported
}

func (s *giteaRepoService) Search(ctx context.Context, opts forge.SearchRepoOpts) ([]forge.Repository, error) {
	perPage := pageSize(opts.PerPage)
	page := opts.Page
	if page <= 0 {
		page = 1
	}

	gOpts := gitea.SearchRepoOptions{
		Keyword:     opts.Query,
		ListOptions: gitea.ListOptions{Page: page, PageSize: perPage},
	}

	// Without a sort the server uses its own default, as it has no relevance
	// sort. With one it defaults to ascending, so ask for descending as on GitHub.
	switch opts.Sort {
	case "stars", "forks", "updated":
		gOpts.Sort = opts.Sort
		gOpts.Order = opts.Order
		if gOpts.Order == "" {
			gOpts.Order = "desc"
		}
	}

	results, resp, err := s.client.SearchRepos(gOpts)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, wrapErr("search repos", resp, err)
	}

	var repos []forge.Repository
	for _, r := range results {
		repos = append(repos, convertGiteaRepo(r))
	}
	return repos, nil
}

func (s *giteaRepoService) SettingsURL(repoHTMLURL string) string {
	return repoHTMLURL + "/settings"
}

func (s *giteaRepoService) WikiURL(repoHTMLURL string) string {
	return repoHTMLURL + "/wiki"
}

func (s *giteaRepoService) ActionsURL(repoHTMLURL string) string {
	return repoHTMLURL + "/actions"
}

func (s *giteaRepoService) ReleasesURL(repoHTMLURL string) string {
	return repoHTMLURL + "/releases"
}

func (s *giteaRepoService) BlobURL(repoHTMLURL, ref, path string) string {
	return repoHTMLURL + "/src/branch/" + ref + "/" + path
}

func boolPtr(b bool) *bool { return &b }
