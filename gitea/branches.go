package gitea

import (
	"context"
	"net/http"
	"strings"

	forge "github.com/git-pkgs/forge"

	"code.gitea.io/sdk/gitea"
)

type giteaBranchService struct {
	client *gitea.Client
	forge  *giteaForge
}

func (f *giteaForge) Branches() forge.BranchService {
	return &giteaBranchService{client: f.client, forge: f}
}

func (s *giteaBranchService) List(ctx context.Context, owner, repo string, opts forge.ListBranchOpts) ([]forge.Branch, error) {
	perPage := pageSize(opts.PerPage)
	page := opts.Page
	if page <= 0 {
		page = 1
	}

	var all []forge.Branch
	for {
		branches, resp, err := s.client.ListRepoBranches(owner, repo, gitea.ListRepoBranchesOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: perPage},
		})
		if err != nil {
			return nil, wrapErr("list branches", resp, err)
		}
		for _, b := range branches {
			branch := forge.Branch{
				Name:      b.Name,
				Protected: b.Protected,
			}
			if b.Commit != nil {
				branch.SHA = b.Commit.ID
			}
			all = append(all, branch)
		}
		if lastPage(resp, len(branches), perPage) || (opts.Limit > 0 && len(all) >= opts.Limit) {
			break
		}
		page++
	}

	if opts.Limit > 0 && len(all) > opts.Limit {
		all = all[:opts.Limit]
	}

	return all, nil
}

func (s *giteaBranchService) Create(ctx context.Context, owner, repo, name, from string) (*forge.Branch, error) {
	b, resp, err := s.client.CreateBranch(owner, repo, gitea.CreateBranchOption{
		BranchName:    name,
		OldBranchName: from,
	})
	if err != nil {
		return nil, wrapErr("create branch", resp, err)
	}

	result := forge.Branch{
		Name: b.Name,
	}
	if b.Commit != nil {
		result.SHA = b.Commit.ID
	}
	return &result, nil
}

func (s *giteaBranchService) Delete(ctx context.Context, owner, repo, name string) error {
	segments := append([]string{"repos", owner, repo, "branches"}, strings.Split(name, "/")...)
	return s.forge.send(ctx, "delete branch", http.MethodDelete, nil, segments...)
}
