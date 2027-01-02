// Package arbinel implements the backend for Arbinel, a Forgejo soft fork. It
// is the Gitea backend plus the endpoints only Arbinel has, which are exposed
// through the optional interfaces in the forges package.
package arbinel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	forge "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/gitea"
	"github.com/git-pkgs/forge/internal/output"
)

const maxErrorBody = 1 << 16

// maxResponseBody caps a response, which for conflicts holds whole files.
var maxResponseBody int64 = 32 << 20

type arbinelForge struct {
	forge.Forge
	forge.RepoMirrorer
	apiURL     string
	token      string
	httpClient *http.Client
}

var (
	_ forge.APIBaseURLProvider  = (*arbinelForge)(nil)
	_ forge.IssueMover          = (*arbinelForge)(nil)
	_ forge.PRConflictResolver  = (*arbinelForge)(nil)
	_ forge.PagesProvider       = (*arbinelForge)(nil)
	_ forge.PackageScanProvider = (*arbinelForge)(nil)
	_ forge.ChangeIDProvider    = (*arbinelForge)(nil)
	_ forge.RepoMirrorer        = (*arbinelForge)(nil)
)

// New creates an Arbinel forge backend.
func New(baseURL, token string, hc *http.Client) forge.Forge {
	f := gitea.New(baseURL, token, hc)
	return &arbinelForge{
		Forge:        f,
		RepoMirrorer: f.(forge.RepoMirrorer),
		apiURL:       strings.TrimRight(baseURL, "/") + "/api/v1",
		token:        token,
		httpClient:   hc,
	}
}

func (f *arbinelForge) APIBaseURL() string { return f.apiURL }

// do sends a request to the path made up of segments, which are escaped, and
// decodes the JSON response into out. A non-nil in is sent as JSON.
func (f *arbinelForge) do(ctx context.Context, method string, in, out any, segments ...string) error {
	var u strings.Builder
	u.WriteString(f.apiURL)
	for _, s := range segments {
		// Clients and servers resolve dot segments, which would send the
		// request to another endpoint.
		if s == "" || s == "." || s == ".." {
			return fmt.Errorf("invalid path segment %q", s)
		}
		u.WriteString("/" + url.PathEscape(s))
	}

	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if f.token != "" {
		req.Header.Set("Authorization", "token "+f.token)
	}

	hc := f.httpClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return forge.ErrNotFound
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return responseError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > maxResponseBody {
		return fmt.Errorf("response from %s exceeds %d bytes", u.String(), maxResponseBody)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding response from %s: %w", u.String(), err)
	}
	return nil
}

// responseError puts the server's message in front of the status, since it
// says what to do about a refused move or resolution.
func responseError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	err := &forge.HTTPError{StatusCode: resp.StatusCode, URL: resp.Request.URL.String(), Body: string(data)}
	var body struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &body)
	if body.Message == "" {
		return err
	}
	return fmt.Errorf("%s: %w", output.Sanitize(body.Message), err)
}

func (f *arbinelForge) MoveIssue(ctx context.Context, owner, repo string, number int, targetOwner, targetRepo string) (*forge.MovedIssue, error) {
	in := struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}{targetOwner, targetRepo}
	var out struct {
		Number     int    `json:"number"`
		HTMLURL    string `json:"html_url"`
		Repository *struct {
			Owner string `json:"owner"`
			Name  string `json:"name"`
		} `json:"repository"`
	}
	err := f.do(ctx, http.MethodPost, in, &out, "repos", owner, repo, "issues", strconv.Itoa(number), "move")
	if err != nil {
		return nil, err
	}
	moved := &forge.MovedIssue{Owner: targetOwner, Repo: targetRepo, Number: out.Number, HTMLURL: out.HTMLURL}
	if out.Repository != nil {
		// The target may have been given by an old name.
		moved.Owner, moved.Repo = out.Repository.Owner, out.Repository.Name
	}
	return moved, nil
}

func (f *arbinelForge) GetPRConflicts(ctx context.Context, owner, repo string, number int) (*forge.PRConflicts, error) {
	var out forge.PRConflicts
	err := f.do(ctx, http.MethodGet, nil, &out, "repos", owner, repo, "pulls", strconv.Itoa(number), "conflicts")
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *arbinelForge) ResolvePRConflicts(ctx context.Context, owner, repo string, number int, opts forge.ResolvePRConflictsOpts) (string, error) {
	for path, content := range opts.Files {
		// Encoding it as JSON would silently replace the invalid bytes.
		if !utf8.ValidString(content) {
			return "", fmt.Errorf("%s is not UTF-8 text", path)
		}
	}
	in := struct {
		HeadSHA string            `json:"head_sha"`
		BaseSHA string            `json:"base_sha"`
		Message string            `json:"message,omitempty"`
		Files   map[string]string `json:"files"`
	}{opts.HeadSHA, opts.BaseSHA, opts.Message, opts.Files}
	var out struct {
		SHA string `json:"sha"`
	}
	err := f.do(ctx, http.MethodPost, in, &out, "repos", owner, repo, "pulls", strconv.Itoa(number), "conflicts")
	if err != nil {
		return "", err
	}
	return out.SHA, nil
}

func (f *arbinelForge) GetPagesStatus(ctx context.Context, owner, repo string) (*forge.PagesStatus, error) {
	var out forge.PagesStatus
	if err := f.do(ctx, http.MethodGet, nil, &out, "repos", owner, repo, "pages", "status"); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *arbinelForge) GetPagesLog(ctx context.Context, owner, repo string) (string, error) {
	var out struct {
		Segments []struct {
			Text string `json:"text"`
		} `json:"segments"`
	}
	if err := f.do(ctx, http.MethodGet, nil, &out, "repos", owner, repo, "pages", "log"); err != nil {
		return "", err
	}
	var log strings.Builder
	for _, s := range out.Segments {
		log.WriteString(s.Text)
	}
	return log.String(), nil
}

func (f *arbinelForge) ListPackageScans(ctx context.Context, owner, packageType, name, version string) ([]forge.PackageScan, error) {
	var out []forge.PackageScan
	err := f.do(ctx, http.MethodGet, nil, &out, "packages", owner, packageType, name, version, "vulnerabilities")
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (f *arbinelForge) GetChangeID(ctx context.Context, owner, repo, ref string) (string, error) {
	if err := forge.ValidateCommitRef(owner, repo, ref); err != nil {
		return "", err
	}
	var out struct {
		ChangeID string `json:"change_id"`
	}
	if err := f.do(ctx, http.MethodGet, nil, &out, "repos", owner, repo, "git", "commits", ref); err != nil {
		return "", forge.CommitRefError(owner, repo, ref, err)
	}
	return out.ChangeID, nil
}
