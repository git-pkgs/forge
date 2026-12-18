package gitea

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"

	forge "github.com/git-pkgs/forge"

	"code.gitea.io/sdk/gitea"
)

type giteaCIService struct {
	client *gitea.Client
	forge  *giteaForge
}

func (f *giteaForge) CI() forge.CIService {
	return &giteaCIService{client: f.client, forge: f}
}

func convertGiteaWorkflowRun(r *gitea.ActionWorkflowRun) forge.CIRun {
	result := forge.CIRun{
		ID:        r.ID,
		Title:     r.DisplayTitle,
		Status:    forge.NormalizeCIStatus(r.Status),
		Branch:    r.HeadBranch,
		SHA:       r.HeadSha,
		Event:     r.Event,
		HTMLURL:   r.HTMLURL,
		CreatedAt: r.StartedAt,
	}

	if r.Conclusion != "" {
		result.Conclusion = forge.NormalizeCIConclusion(r.Conclusion)
	}

	if r.Actor != nil {
		result.Author = forge.User{
			Login:     r.Actor.UserName,
			AvatarURL: r.Actor.AvatarURL,
		}
	}

	if !r.CompletedAt.IsZero() {
		t := r.CompletedAt
		result.FinishedAt = &t
	}

	return result
}

func convertGiteaWorkflowJob(j *gitea.ActionWorkflowJob) forge.CIJob {
	job := forge.CIJob{
		ID:         j.ID,
		Name:       j.Name,
		Status:     forge.NormalizeCIStatus(j.Status),
		Conclusion: forge.NormalizeCIConclusion(j.Conclusion),
		HTMLURL:    j.HTMLURL,
	}
	if !j.StartedAt.IsZero() {
		t := j.StartedAt
		job.StartedAt = &t
	}
	if !j.CompletedAt.IsZero() {
		t := j.CompletedAt
		job.FinishedAt = &t
	}
	return job
}

func (s *giteaCIService) ListRuns(ctx context.Context, owner, repo string, opts forge.ListCIRunOpts) ([]forge.CIRun, error) {
	perPage := pageSize(opts.PerPage)
	first := max(opts.Page, 1)

	var all []forge.CIRun
	seen := 0
	for page := first; ; page++ {
		var resp actionRunList
		header, err := s.getRepoJSON(ctx, "list workflow runs", owner, repo, "actions/runs", actionRunQuery(opts, page, perPage), &resp)
		if err != nil {
			return nil, err
		}
		runs := resp.WorkflowRuns
		capped := len(runs) > 0 && runs[0].isForgejo() && filtersRuns(opts) && seen+len(runs) >= maxFilteredRuns
		if capped {
			runs = runs[:maxFilteredRuns-seen]
		}
		for _, r := range runs {
			if r.isForgejo() && opts.Workflow != "" && !isWorkflowFile(opts.Workflow) {
				return nil, fmt.Errorf("list workflow runs: Forgejo needs the workflow's file name, such as ci.yml, not %q", opts.Workflow)
			}
			if matchesRunOpts(r, opts) {
				all = append(all, convertActionRun(r))
			}
		}
		got := len(resp.WorkflowRuns)
		seen += got
		fromStart := seen
		if first > 1 {
			fromStart = -1
		}
		if capped || lastRunPage(header, got, perPage, fromStart, resp.TotalCount) || (opts.Limit > 0 && len(all) >= opts.Limit) {
			break
		}
	}

	if opts.Limit > 0 && len(all) > opts.Limit {
		all = all[:opts.Limit]
	}

	return all, nil
}

func (s *giteaCIService) GetRun(ctx context.Context, owner, repo string, runID int64) (*forge.CIRun, error) {
	path := fmt.Sprintf("actions/runs/%d", runID)
	var r actionRun
	if _, err := s.getRepoJSON(ctx, "get workflow run", owner, repo, path, nil, &r); err != nil {
		return nil, err
	}
	result := convertActionRun(&r)

	seen := 0
	for page := 1; ; page++ {
		var list actionJobList
		query := url.Values{"page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(defaultPageSize)}}
		header, err := s.getRepoJSON(ctx, "list workflow run jobs", owner, repo, path+"/jobs", query, &list)
		if err != nil {
			// Servers without the jobs endpoint answer 404 on page 1.
			if page == 1 && errors.Is(err, forge.ErrNotFound) {
				break
			}
			return nil, err
		}
		for _, j := range list.jobs {
			job := convertGiteaWorkflowJob(j)
			if list.forgejo {
				job.Status, job.Conclusion = forgejoActionStatus(j.Status)
			}
			result.Jobs = append(result.Jobs, job)
		}
		seen += len(list.jobs)
		// Forgejo returns all jobs at once, whatever the page.
		if list.forgejo || lastRunPage(header, len(list.jobs), defaultPageSize, seen, list.total) {
			break
		}
	}

	return &result, nil
}

func (s *giteaCIService) TriggerRun(_ context.Context, _, _ string, _ forge.TriggerCIRunOpts) error {
	return forge.ErrNotSupported
}

func (s *giteaCIService) CancelRun(_ context.Context, _, _ string, _ int64) error {
	return forge.ErrNotSupported
}

func (s *giteaCIService) RetryRun(_ context.Context, _, _ string, _ int64) error {
	return forge.ErrNotSupported
}

func (s *giteaCIService) GetJobLog(_ context.Context, owner, repo string, jobID int64) (io.ReadCloser, error) {
	data, resp, err := s.client.GetRepoActionJobLogs(owner, repo, jobID)
	if err != nil {
		return nil, wrapErr("get job log", resp, err)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}
