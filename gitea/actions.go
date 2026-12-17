package gitea

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	forge "github.com/git-pkgs/forge"

	"code.gitea.io/sdk/gitea"
)

// maxFilteredRuns caps how many runs a filtered listing searches on Forgejo,
// which filters by user only locally, and by branch, SHA and workflow only
// locally in older releases. Without it, a filter with few or no matches
// would cost a request for every page of the repository's history.
const maxFilteredRuns = 1000

// maxActionsResponseBytes caps the body of a run or job listing.
const maxActionsResponseBytes = 16 << 20

// actionRun decodes a workflow run from either Gitea or Forgejo.
type actionRun struct {
	gitea.ActionWorkflowRun

	// IndexInRepo is set on every Forgejo run and never on a Gitea one.
	IndexInRepo int64       `json:"index_in_repo"`
	Title       string      `json:"title"`
	PrettyRef   string      `json:"prettyref"`
	CommitSHA   string      `json:"commit_sha"`
	WorkflowID  string      `json:"workflow_id"`
	TriggerUser *gitea.User `json:"trigger_user"`
	Created     time.Time   `json:"created"`
	Updated     time.Time   `json:"updated"`
	Stopped     time.Time   `json:"stopped"`
}

func (r *actionRun) isForgejo() bool { return r.IndexInRepo != 0 }

type actionRunList struct {
	TotalCount   int64        `json:"total_count"`
	WorkflowRuns []*actionRun `json:"workflow_runs"`
}

// actionJobList decodes the jobs of a run, which Gitea wraps in an object and
// Forgejo returns as a plain array.
type actionJobList struct {
	jobs    []*gitea.ActionWorkflowJob
	total   int64
	forgejo bool
}

func (l *actionJobList) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		l.forgejo = true
		return json.Unmarshal(data, &l.jobs)
	}
	var resp gitea.ActionWorkflowJobsResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	l.jobs, l.total = resp.Jobs, resp.TotalCount
	return nil
}

func convertActionRun(r *actionRun) forge.CIRun {
	if !r.isForgejo() {
		return convertGiteaWorkflowRun(&r.ActionWorkflowRun)
	}
	result := forge.CIRun{
		ID:         r.ID,
		Title:      r.Title,
		Branch:     r.PrettyRef,
		SHA:        r.CommitSHA,
		Event:      r.Event,
		HTMLURL:    r.HTMLURL,
		CreatedAt:  r.Created,
		UpdatedAt:  r.Updated,
		FinishedAt: actionTime(r.Stopped),
	}
	result.Status, result.Conclusion = forgejoActionStatus(r.Status)
	if r.TriggerUser != nil {
		result.Author = forge.User{
			Login:     r.TriggerUser.UserName,
			AvatarURL: r.TriggerUser.AvatarURL,
		}
	}
	return result
}

// forgejoActionStatus splits Forgejo's single status into a status and a
// conclusion, the way Gitea reports them. A blocked run or job waits for
// another job or an approval, which Gitea reports as waiting.
func forgejoActionStatus(status string) (forge.CIStatus, forge.CIConclusion) {
	switch status {
	case "success", "failure", "cancelled", "skipped":
		return forge.CIStatusCompleted, forge.NormalizeCIConclusion(status)
	case "blocked":
		return forge.CIStatusQueued, ""
	}
	return forge.NormalizeCIStatus(status), ""
}

// actionTime returns nil for an unset time, which Forgejo has sent both as
// null and as the Unix epoch.
func actionTime(t time.Time) *time.Time {
	if t.Unix() <= 0 {
		return nil
	}
	return &t
}

// isWorkflowFile reports whether workflow is a file name rather than the name
// given inside the file. Forgejo only knows runs by the former.
func isWorkflowFile(workflow string) bool {
	return strings.HasSuffix(workflow, ".yml") || strings.HasSuffix(workflow, ".yaml")
}

// matchesRunOpts applies the filters Forgejo has no query parameter for, or
// ignores in releases that predate the parameter.
func matchesRunOpts(r *actionRun, opts forge.ListCIRunOpts) bool {
	if !r.isForgejo() {
		return true
	}
	// Forgejo stores a pull_request run under refs/pull/<n>/head, so a branch
	// misses it while the SHA matches.
	if opts.SHA != "" {
		if !strings.EqualFold(r.CommitSHA, opts.SHA) {
			return false
		}
	} else if opts.Branch != "" && r.PrettyRef != opts.Branch {
		return false
	}
	if opts.Workflow != "" && r.WorkflowID != opts.Workflow {
		return false
	}
	if opts.User != "" && (r.TriggerUser == nil || !strings.EqualFold(r.TriggerUser.UserName, opts.User)) {
		return false
	}
	return true
}

func actionRunQuery(opts forge.ListCIRunOpts, page, perPage int) url.Values {
	q := url.Values{
		"page":  {strconv.Itoa(page)},
		"limit": {strconv.Itoa(perPage)},
	}
	// Gitea and Forgejo name these differently and each ignores the other's.
	if opts.SHA != "" {
		q.Set("head_sha", opts.SHA)
	} else if opts.Branch != "" {
		q.Set("branch", opts.Branch)
		q.Set("ref", "refs/heads/"+opts.Branch)
	}
	if isWorkflowFile(opts.Workflow) {
		q.Set("workflow_id", opts.Workflow)
	}
	if opts.Status != "" {
		q.Set("status", opts.Status)
	}
	if opts.User != "" {
		q.Set("actor", opts.User)
	}
	return q
}

// filtersRuns reports whether opts holds a filter that Forgejo may apply only
// locally.
func filtersRuns(opts forge.ListCIRunOpts) bool {
	return opts.Branch != "" || opts.SHA != "" || opts.Workflow != "" || opts.User != ""
}

// nextLink matches the next relation, whose quotes are optional in RFC 8288.
var nextLink = regexp.MustCompile(`(?i);\s*rel="?next\b`)

// lastRunPage reports whether a page with got runs was the final one. seen
// counts the runs since page 1, or is -1 if the listing started later.
func lastRunPage(header http.Header, got, perPage, seen int, total int64) bool {
	if got == 0 {
		return true
	}
	// Servers may clamp the page size, so a short page isn't always the last
	// one. Gitea sends Link headers here, and Forgejo only the total.
	if link := header.Get("Link"); link != "" {
		return !nextLink.MatchString(link)
	}
	if seen >= 0 && total > 0 {
		return int64(seen) >= total
	}
	return got < perPage
}

// getRepoJSON decodes the JSON at path below owner/repo into out and returns
// the response headers, for responses the SDK's types don't fit.
func (s *giteaCIService) getRepoJSON(ctx context.Context, op, owner, repo, path string, query url.Values, out any) (http.Header, error) {
	for _, segment := range []string{owner, repo} {
		if segment == "" || segment == "." || segment == ".." {
			return nil, fmt.Errorf("%s: invalid repository %q", op, owner+"/"+repo)
		}
	}
	u := fmt.Sprintf("%s/repos/%s/%s/%s", s.forge.APIBaseURL(), url.PathEscape(owner), url.PathEscape(repo), path)
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if s.forge.token != "" {
		req.Header.Set("Authorization", "token "+s.forge.token)
	}

	hc := s.forge.httpClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		var body struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body)
		return nil, wrapErr(op, &gitea.Response{Response: resp}, errors.New(body.Message))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxActionsResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if len(data) > maxActionsResponseBytes {
		return nil, fmt.Errorf("%s: response exceeds %d bytes", op, maxActionsResponseBytes)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("%s: decoding response: %w", op, err)
	}
	return resp.Header, nil
}
