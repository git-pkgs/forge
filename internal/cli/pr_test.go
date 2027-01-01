package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/resolve"
)

func TestPRCmd(t *testing.T) {
	cmd := prCmd
	if cmd.Use != "pr" {
		t.Errorf("expected Use=pr, got %s", cmd.Use)
	}

	if len(cmd.Aliases) != 1 || cmd.Aliases[0] != "mr" {
		t.Errorf("expected alias mr, got %v", cmd.Aliases)
	}

	subcommands := cmd.Commands()
	want := map[string]bool{
		"view":    false,
		"list":    false,
		"create":  false,
		"close":   false,
		"reopen":  false,
		"edit":    false,
		"merge":   false,
		"diff":    false,
		"comment": false,
	}

	for _, sub := range subcommands {
		if _, ok := want[sub.Name()]; ok {
			want[sub.Name()] = true
		}
	}

	for name, found := range want {
		if !found {
			t.Errorf("missing subcommand: %s", name)
		}
	}
}

func TestPRCmdAlias(t *testing.T) {
	// Verify the mr alias is registered on the root command
	found := false
	for _, cmd := range rootCmd.Commands() {
		if cmd.Use == "pr" {
			for _, alias := range cmd.Aliases {
				if alias == "mr" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Error("expected mr alias on pr command")
	}
}

func TestPRViewInvalidNumber(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"pr", "view", "notanumber"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for non-numeric PR number")
	}
	if !strings.Contains(err.Error(), "invalid PR number") {
		t.Errorf("expected 'invalid PR number' in error, got: %s", err)
	}
}

func TestPRCreateRequiresTitleAndHead(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"pr", "create"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for missing title")
	}
	if !strings.Contains(err.Error(), "--title is required") {
		t.Errorf("expected '--title is required' in error, got: %s", err)
	}
}

func TestPRCreateRequiresHead(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"pr", "create", "--title", "test"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for missing head")
	}
	if !strings.Contains(err.Error(), "--head is required") {
		t.Errorf("expected '--head is required' in error, got: %s", err)
	}
}

func TestPRCreatePushesHeadBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	remoteDir := filepath.Join(t.TempDir(), "remote.git")
	t.Chdir(dir)
	mustGit(t, "", "init", "--bare", "-q", remoteDir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-q", "-m", "initial commit")
	mustGit(t, dir, "checkout", "-q", "-b", "feature")
	mustGit(t, dir, "remote", "add", "origin", remoteDir)

	prs := &mockPRService{
		qualifiedHeads: true,
		createResult: &forges.PullRequest{
			Number:  1,
			HTMLURL: "https://example.com/pulls/1",
			Base:    forges.PRBranch{Ref: "main"},
		},
	}
	resolve.SetTestForge(&mockForge{prService: prs}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("origin")

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "forkowner:feature", "--push"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create: %v", err)
	}

	if prs.createCalls != 1 {
		t.Fatalf("Create calls = %d, want 1", prs.createCalls)
	}
	if prs.createOpts.Head != "forkowner:feature" {
		t.Fatalf("Create head = %q, want %q", prs.createOpts.Head, "forkowner:feature")
	}
	localSHA := gitOutput(t, dir, "rev-parse", "refs/heads/feature")
	remoteSHA := gitOutput(t, "", "--git-dir", remoteDir, "rev-parse", "refs/heads/feature")
	if remoteSHA != localSHA {
		t.Fatalf("remote branch SHA = %q, want %q", remoteSHA, localSHA)
	}
	base := gitOutput(t, dir, "config", "--local", "--get", "branch.feature.forge-merge-base")
	if base != "main" {
		t.Fatalf("cached base branch = %q, want %q", base, "main")
	}
}

// fillRepo creates a repository with a main branch mirrored at origin/main and
// a checked out feature branch holding the commits given as -m argument lists.
func fillRepo(t *testing.T, commits ...[]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	remoteDir := filepath.Join(t.TempDir(), "remote.git")
	t.Chdir(dir)
	mustGit(t, "", "init", "--bare", "-q", remoteDir)
	mustGit(t, dir, "init", "-q", "-b", "main")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "initial commit")
	mustGit(t, dir, "remote", "add", "origin", remoteDir)
	mustGit(t, dir, "push", "-q", "origin", "main")
	mustGit(t, dir, "checkout", "-q", "-b", "add-new_feature")
	for _, message := range commits {
		args := []string{"commit", "-q", "--allow-empty"}
		for _, paragraph := range message {
			args = append(args, "-m", paragraph)
		}
		mustGit(t, dir, args...)
	}
	return dir
}

type mockDefaultBranchRepoService struct {
	forges.RepoService
	defaultBranch string
	err           error
}

func (m *mockDefaultBranchRepoService) Get(_ context.Context, _, _ string) (*forges.Repository, error) {
	if m.err != nil {
		return nil, m.err
	}
	return &forges.Repository{DefaultBranch: m.defaultBranch}, nil
}

func setFillForge(t *testing.T, repos forges.RepoService) *mockPRService {
	t.Helper()
	prs := &mockPRService{createResult: &forges.PullRequest{Number: 1, HTMLURL: "https://example.com/pulls/1"}}
	resolve.SetTestForge(&mockForge{prService: prs, repoService: repos}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("origin")
	return prs
}

func TestPRCreateFill(t *testing.T) {
	tests := []struct {
		name      string
		commits   [][]string
		args      []string
		wantTitle string
		wantBody  string
	}{
		{
			name:      "single commit supplies title and body",
			commits:   [][]string{{"Add the thing", "Explains why.\n\nIn detail."}},
			wantTitle: "Add the thing",
			wantBody:  "Explains why.\n\nIn detail.",
		},
		{
			name:      "single commit without a body",
			commits:   [][]string{{"Add the thing"}},
			wantTitle: "Add the thing",
		},
		{
			name:      "several commits use the branch name and list subjects oldest first",
			commits:   [][]string{{"First change", "Ignored body"}, {"Second change"}},
			wantTitle: "add new feature",
			wantBody:  "- First change\n- Second change",
		},
		{
			name:      "explicit title wins",
			commits:   [][]string{{"Add the thing", "Commit body"}},
			args:      []string{"--title", "Explicit title"},
			wantTitle: "Explicit title",
			wantBody:  "Commit body",
		},
		{
			name:      "explicit body wins",
			commits:   [][]string{{"Add the thing", "Commit body"}},
			args:      []string{"--body", "Explicit body"},
			wantTitle: "Add the thing",
			wantBody:  "Explicit body",
		},
		{
			name:      "explicitly empty body wins",
			commits:   [][]string{{"Add the thing", "Commit body"}},
			args:      []string{"--body", ""},
			wantTitle: "Add the thing",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fillRepo(t, tt.commits...)
			prs := setFillForge(t, &mockDefaultBranchRepoService{defaultBranch: "main"})

			cmd := prCreateCmd()
			cmd.SetArgs(append([]string{"--fill"}, tt.args...))
			if err := cmd.Execute(); err != nil {
				t.Fatalf("pr create --fill: %v", err)
			}

			if prs.createCalls != 1 {
				t.Fatalf("Create calls = %d, want 1", prs.createCalls)
			}
			if prs.createOpts.Title != tt.wantTitle {
				t.Errorf("title = %q, want %q", prs.createOpts.Title, tt.wantTitle)
			}
			if prs.createOpts.Body != tt.wantBody {
				t.Errorf("body = %q, want %q", prs.createOpts.Body, tt.wantBody)
			}
			if prs.createOpts.Head != "add-new_feature" {
				t.Errorf("head = %q, want the current branch", prs.createOpts.Head)
			}
			if prs.createOpts.Base != "main" {
				t.Errorf("base = %q, want the default branch", prs.createOpts.Base)
			}
		})
	}
}

func TestPRCreateFillPrefersRemoteBase(t *testing.T) {
	dir := fillRepo(t, []string{"Feature change"})
	// origin/main has moved past the local main and the feature branch is built
	// on it, so only the newest commit is part of the pull request.
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "Second feature change")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/main", gitOutput(t, dir, "rev-parse", "HEAD~1"))
	prs := setFillForge(t, &mockDefaultBranchRepoService{defaultBranch: "main"})

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--fill"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --fill: %v", err)
	}
	if prs.createOpts.Title != "Second feature change" {
		t.Errorf("title = %q, want only the commit missing from origin/main", prs.createOpts.Title)
	}
}

func TestPRCreateFillUsesTargetRepositoryRemote(t *testing.T) {
	dir := fillRepo(t, []string{"Upstream change"}, []string{"Feature change"})
	// origin is a fork whose main is behind upstream, and the feature branch
	// is built on upstream/main, so only the newest commit is part of the PR.
	mustGit(t, dir, "remote", "set-url", "origin", "https://github.com/forkowner/repo.git")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/upstream/repo.git")
	mustGit(t, dir, "update-ref", "refs/remotes/upstream/main", gitOutput(t, dir, "rev-parse", "HEAD~1"))
	prs := &mockPRService{
		qualifiedHeads: true,
		createResult:   &forges.PullRequest{Number: 1, HTMLURL: "https://github.com/upstream/repo/pull/1"},
	}
	resolve.SetTestForge(&mockForge{prService: prs, repoService: &mockDefaultBranchRepoService{defaultBranch: "main"}}, "upstream", "repo", "github.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("origin")

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--fill", "--head", "forkowner:add-new_feature"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --fill: %v", err)
	}
	if prs.createOpts.Title != "Feature change" {
		t.Errorf("title = %q, want only the commit missing from upstream/main", prs.createOpts.Title)
	}
}

func TestPRCreateFillFallsBackToLocalBase(t *testing.T) {
	dir := fillRepo(t, []string{"Feature change"})
	mustGit(t, dir, "branch", "develop", "main")
	prs := setFillForge(t, &mockDefaultBranchRepoService{defaultBranch: "main"})

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--fill", "--base", "develop"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --fill: %v", err)
	}
	if prs.createOpts.Base != "develop" {
		t.Errorf("base = %q, want %q", prs.createOpts.Base, "develop")
	}
	if prs.createOpts.Title != "Feature change" {
		t.Errorf("title = %q, want %q", prs.createOpts.Title, "Feature change")
	}
}

func TestPRCreateFillExplicitHead(t *testing.T) {
	dir := fillRepo(t, []string{"Feature change"})
	mustGit(t, dir, "checkout", "-q", "main")
	prs := setFillForge(t, &mockDefaultBranchRepoService{defaultBranch: "main"})
	prs.qualifiedHeads = true

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--fill", "--head", "forkowner:add-new_feature"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --fill: %v", err)
	}
	if prs.createOpts.Head != "forkowner:add-new_feature" {
		t.Errorf("head = %q, want the qualified head", prs.createOpts.Head)
	}
	if prs.createOpts.Title != "Feature change" {
		t.Errorf("title = %q, want %q", prs.createOpts.Title, "Feature change")
	}
}

func TestPRCreateFillDoesNotPushOnFailure(t *testing.T) {
	dir := fillRepo(t)
	prs := setFillForge(t, &mockDefaultBranchRepoService{defaultBranch: "main"})

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--fill", "--push"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "no commits") {
		t.Fatalf("pr create --fill error = %v, want no-commits error", err)
	}
	if prs.createCalls != 0 {
		t.Errorf("Create calls = %d, want 0", prs.createCalls)
	}
	remoteURL := gitOutput(t, dir, "remote", "get-url", "origin")
	if out := gitOutput(t, "", "--git-dir", remoteURL, "branch", "--list", "add-new_feature"); out != "" {
		t.Errorf("head branch was pushed: %q", out)
	}
}

func TestPRCreateFillErrors(t *testing.T) {
	lookupErr := errors.New("lookup failed")
	tests := []struct {
		name  string
		repos forges.RepoService
		setup func(t *testing.T, dir string)
		args  []string
		want  string
	}{
		{
			name:  "default branch lookup fails",
			repos: &mockDefaultBranchRepoService{err: lookupErr},
			want:  "looking up default branch: lookup failed",
		},
		{
			name:  "repository has no default branch",
			repos: &mockDefaultBranchRepoService{},
			want:  "use --base",
		},
		{
			name: "base branch missing locally",
			args: []string{"--base", "missing"},
			want: `base branch "missing" not found locally`,
		},
		{
			name: "head branch missing locally",
			args: []string{"--head", "missing"},
			want: `head branch "missing" not found locally`,
		},
		{
			name: "invalid qualified head",
			args: []string{"--head", ":feature"},
			want: "invalid qualified head",
		},
		{
			name: "detached HEAD",
			setup: func(t *testing.T, dir string) {
				mustGit(t, dir, "checkout", "-q", "--detach")
			},
			want: "--head is required when not on a branch",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := fillRepo(t, []string{"Feature change"})
			if tt.setup != nil {
				tt.setup(t, dir)
			}
			repos := tt.repos
			if repos == nil {
				repos = &mockDefaultBranchRepoService{defaultBranch: "main"}
			}
			prs := setFillForge(t, repos)

			cmd := prCreateCmd()
			cmd.SetArgs(append([]string{"--fill"}, tt.args...))
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("pr create --fill error = %v, want %q", err, tt.want)
			}
			if prs.createCalls != 0 {
				t.Errorf("Create calls = %d, want 0", prs.createCalls)
			}
		})
	}
}

func TestPRCreatePushRejectsQualifiedHeadForUnsupportedForge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")

	prs := &mockPRService{}
	resolve.SetTestForge(&mockForge{prService: prs}, "upstream", "repo", "gitlab.com")
	t.Cleanup(resolve.ResetTestForge)

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "forkowner:feature", "--push"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "qualified head") {
		t.Fatalf("pr create error = %v, want unsupported qualified-head error", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0", prs.createCalls)
	}
}

func TestPRCreatePushRejectsForkForUnsupportedForge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "fork", "https://gitlab.com/forkowner/repo.git")

	prs := &mockPRService{}
	resolve.SetTestForge(&mockForge{prService: prs}, "upstream", "repo", "gitlab.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("fork")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "fork pushes are not supported") {
		t.Fatalf("pr create error = %v, want unsupported fork-push error", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0", prs.createCalls)
	}
}

func TestPRCreatePushRejectsUnqualifiedForkHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "fork", "https://github.com/upstream/repo.git")
	mustGit(t, dir, "remote", "set-url", "--push", "fork", "https://github.com/forkowner/repo.git")

	prs := &mockPRService{qualifiedHeads: true}
	resolve.SetTestForge(&mockForge{prService: prs}, "upstream", "repo", "github.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("fork")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "use --head forkowner:feature") {
		t.Fatalf("pr create error = %v, want qualified-head guidance", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0", prs.createCalls)
	}
}

func TestValidatePushRemoteAllowsRenamedQualifiedFork(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "fork", "https://github.com/forkowner/renamed-fork.git")
	resolve.SetRemote("fork")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	err := validatePushRemote(context.Background(), resolve.RemoteName(), "github.com", "upstream", "repo", "forkowner", "feature", true)
	if err != nil {
		t.Fatalf("validatePushRemote: %v", err)
	}
}

func TestValidatePushRemoteRejectsQualifiedSameOwnerDifferentRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "other", "https://github.com/acme/other.git")
	resolve.SetRemote("other")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	err := validatePushRemote(context.Background(), resolve.RemoteName(), "github.com", "acme", "base", "acme", "feature", true)
	if err == nil || !strings.Contains(err.Error(), "repository \"other\" does not match target repository \"base\"") {
		t.Fatalf("validatePushRemote error = %v, want repository-mismatch error", err)
	}
}

func TestPRCreatePushRejectsMismatchedQualifiedOwner(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "fork", "https://github.com/forkowner/repo.git")

	prs := &mockPRService{qualifiedHeads: true}
	resolve.SetTestForge(&mockForge{prService: prs}, "upstream", "repo", "github.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("fork")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "otherowner:feature", "--push"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "head owner \"otherowner\" does not match") {
		t.Fatalf("pr create error = %v, want owner-mismatch error", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0", prs.createCalls)
	}
}

func TestSplitPRHead(t *testing.T) {
	tests := []struct {
		head       string
		wantOwner  string
		wantBranch string
		wantErr    bool
	}{
		{head: "feature", wantBranch: "feature"},
		{head: "forkowner:feature", wantOwner: "forkowner", wantBranch: "feature"},
		{head: ":feature", wantErr: true},
		{head: "forkowner:", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.head, func(t *testing.T) {
			owner, branch, err := splitPRHead(tt.head)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("splitPRHead: %v", err)
			}
			if owner != tt.wantOwner || branch != tt.wantBranch {
				t.Fatalf("splitPRHead = %q, %q, want %q, %q", owner, branch, tt.wantOwner, tt.wantBranch)
			}
		})
	}
}

func TestPRCreatePushFailurePreventsCreate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")

	prs := &mockPRService{}
	resolve.SetTestForge(&mockForge{prService: prs}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("missing")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "pushing head branch") {
		t.Fatalf("pr create error = %v, want push error", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0", prs.createCalls)
	}
}

func TestPRCreatePushSameRepoLookupPrecedesCreate(t *testing.T) {
	fillRepo(t, []string{"Feature change"})

	var events []string
	commits := &stubCommits{
		errs:      []error{nil},
		onResolve: func() { events = append(events, "resolve") },
	}
	prs := &mockPRService{
		createResult: &forges.PullRequest{Number: 1, HTMLURL: "https://example.com/pulls/1"},
		onCreate:     func() { events = append(events, "create") },
	}
	resolve.SetTestForge(&mockForge{prService: prs, commitService: commits}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "add-new_feature", "--push"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --push: %v", err)
	}
	if got := strings.Join(events, ","); got != "resolve,create" {
		t.Errorf("events = %q, want branch lookup before Create", got)
	}
	if prs.createCalls != 1 {
		t.Errorf("Create calls = %d, want 1", prs.createCalls)
	}
}

func TestPRCreatePushForkHeadSkipsBranchLookup(t *testing.T) {
	fillRepo(t, []string{"Feature change"})

	commits := &stubCommits{errs: []error{nil}}
	prs := &mockPRService{
		qualifiedHeads: true,
		createResult:   &forges.PullRequest{Number: 1, HTMLURL: "https://example.com/pulls/1"},
	}
	resolve.SetTestForge(&mockForge{prService: prs, commitService: commits}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "forkowner:add-new_feature", "--push"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --push: %v", err)
	}
	if commits.calls != 0 {
		t.Errorf("ResolveCommit calls = %d, want 0 for a fork head", commits.calls)
	}
	if prs.createCalls != 1 {
		t.Errorf("Create calls = %d, want 1", prs.createCalls)
	}
}

func TestPRCreatePushCreateDespiteLookupFailure(t *testing.T) {
	fillRepo(t, []string{"Feature change"})

	commits := &stubCommits{errs: []error{forges.ErrUnauthorized}}
	prs := &mockPRService{
		createResult: &forges.PullRequest{Number: 1, HTMLURL: "https://example.com/pulls/1"},
	}
	resolve.SetTestForge(&mockForge{prService: prs, commitService: commits}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "add-new_feature", "--push"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create --push: %v", err)
	}
	if commits.calls != 1 {
		t.Errorf("ResolveCommit calls = %d, want 1 (no retry on non-not-found error)", commits.calls)
	}
	if prs.createCalls != 1 {
		t.Errorf("Create calls = %d, want 1 despite lookup failure", prs.createCalls)
	}
}

func TestPRCreatePushCancellationStopsCreate(t *testing.T) {
	fillRepo(t, []string{"Feature change"})

	ctx, cancel := context.WithCancel(context.Background())
	commits := &stubCommits{
		errs:      []error{forges.ErrNotFound},
		onResolve: func() { cancel() }, // cancel during the first lookup
	}
	prs := &mockPRService{
		createResult: &forges.PullRequest{Number: 1, HTMLURL: "https://example.com/pulls/1"},
	}
	resolve.SetTestForge(&mockForge{prService: prs, commitService: commits}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "add-new_feature", "--push"})
	err := cmd.ExecuteContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pr create --push error = %v, want context.Canceled", err)
	}
	if prs.createCalls != 0 {
		t.Errorf("Create calls = %d, want 0 after cancellation", prs.createCalls)
	}
}

func TestPRMergeInvalidNumber(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"pr", "merge", "abc"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "invalid PR number") {
		t.Errorf("expected 'invalid PR number' in error, got: %s", err)
	}
}

func TestPRDiffRequiresArg(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"pr", "diff"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for missing argument")
	}
}

func TestFindPRForCurrentBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)

	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/testowner/testrepo.git")

	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-m", "init")
	mustGit(t, dir, "checkout", "-b", "feature")
	mustGit(t, dir, "config", "branch.feature.remote", "origin")

	// Set up mock forge that returns a PR for our branch
	mockPR := &mockPRService{
		listResult: []forges.PullRequest{
			{
				Number: 99,
				State:  "open",
				Head: forges.PRBranch{
					Ref: "feature",
				},
			},
		},
	}
	resolve.SetTestForge(
		&mockForge{prService: mockPR},
		"testowner", "testrepo", "github.com",
	)
	t.Cleanup(resolve.ResetTestForge)

	ctx := context.Background()
	forge, owner, repo, domain, err := resolve.Repo("", "")
	if err != nil {
		t.Fatalf("resolve.Repo: %v", err)
	}

	n, err := findPRForCurrentBranch(ctx, forge, domain, owner, repo)
	if err != nil {
		t.Fatalf("findPRForCurrentBranch: %v", err)
	}
	if n != 99 {
		t.Errorf("got %d, want 99", n)
	}

	// The PR number should now be cached
	cached, err := git.GetCachedPR(ctx, "", "feature")
	if err != nil {
		t.Fatalf("git.GetCachedPR after find: %v", err)
	}
	if cached.Number != 99 {
		t.Errorf("cached PR = %d, want 99", cached.Number)
	}
}

func TestFindPRForCurrentBranch_OpenWinsOverClosed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)

	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/testowner/testrepo.git")

	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-m", "init")
	mustGit(t, dir, "checkout", "-b", "feature")
	mustGit(t, dir, "config", "branch.feature.remote", "origin")

	// Mock forge returns both a closed and open PR for the same branch
	mockPR := &mockPRService{
		listResult: []forges.PullRequest{
			{
				Number: 50,
				State:  "closed",
				Head: forges.PRBranch{
					Ref: "feature",
				},
			},
			{
				Number: 99,
				State:  "open",
				Head: forges.PRBranch{
					Ref: "feature",
				},
			},
		},
	}
	resolve.SetTestForge(
		&mockForge{prService: mockPR},
		"testowner", "testrepo", "github.com",
	)
	t.Cleanup(resolve.ResetTestForge)

	ctx := context.Background()
	forge, owner, repo, domain, err := resolve.Repo("", "")
	if err != nil {
		t.Fatalf("resolve.Repo: %v", err)
	}

	n, err := findPRForCurrentBranch(ctx, forge, domain, owner, repo)
	if err != nil {
		t.Fatalf("findPRForCurrentBranch: %v", err)
	}
	if n != 99 {
		t.Errorf("got %d, want 99 (the open PR should win over closed)", n)
	}

	// The open PR should be cached
	cached, err := git.GetCachedPR(ctx, "", "feature")
	if err != nil {
		t.Fatalf("git.GetCachedPR after find: %v", err)
	}
	if cached.Number != 99 {
		t.Errorf("cached PR = %d, want 99", cached.Number)
	}
}

func TestFindPRForCurrentBranch_ClosedPRNotCached(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)

	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/testowner/testrepo.git")

	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-m", "init")
	mustGit(t, dir, "checkout", "-b", "feature")
	mustGit(t, dir, "config", "branch.feature.remote", "origin")

	// Mock forge returns only a closed PR
	mockPR := &mockPRService{
		listResult: []forges.PullRequest{
			{
				Number: 42,
				State:  "closed",
				Head: forges.PRBranch{
					Ref: "feature",
				},
			},
		},
	}
	resolve.SetTestForge(
		&mockForge{prService: mockPR},
		"testowner", "testrepo", "github.com",
	)
	t.Cleanup(resolve.ResetTestForge)

	ctx := context.Background()
	forge, owner, repo, domain, err := resolve.Repo("", "")
	if err != nil {
		t.Fatalf("resolve.Repo: %v", err)
	}

	n, err := findPRForCurrentBranch(ctx, forge, domain, owner, repo)
	if err != nil {
		t.Fatalf("findPRForCurrentBranch: %v", err)
	}
	if n != 42 {
		t.Errorf("got %d, want 42 (the closed PR should be returned)", n)
	}

	// Closed PRs should NOT be cached - GetCachedPR should find nothing
	_, err = git.GetCachedPR(ctx, "", "feature")
	if err == nil {
		t.Error("expected git.GetCachedPR to return error for uncached closed PR, got nil")
	}
}

// mustGit runs a git command in dir (with global/system config isolated),
// failing the test on error. Passing "" for dir runs in the current directory.
func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestPRViewJSONFlagNotSupported(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "generic field",
			args: []string{"pr", "view", "--json=title", "1"},
			want: "--json is not supported; use --output json instead (field selection is not supported)\n\nTry: forge --output json pr view <number>",
		},
		{
			name: "comments field",
			args: []string{"pr", "view", "--json=comments", "1"},
			want: "--json is not supported; use --output json instead (field selection is not supported)\n\nTry: forge --output json pr view <number>\n     forge pr view --comments <number>",
		},
		{
			name: "reviews field",
			args: []string{"pr", "view", "--json=reviews", "1"},
			want: "--json is not supported; use --output json instead (field selection is not supported)\n\nTry: forge --output json pr view <number>\n     forge pr review list <number>",
		},
		{
			name: "both fields",
			args: []string{"pr", "view", "--json=reviews,comments", "1"},
			want: "--json is not supported; use --output json instead (field selection is not supported)\n\nTry: forge --output json pr view <number>\n     forge pr view --comments <number>\n     forge pr review list <number>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			rootCmd.SetOut(&buf)
			rootCmd.SetErr(&buf)
			rootCmd.SetArgs(tt.args)

			err := rootCmd.Execute()
			if err == nil {
				t.Fatal("expected error for --json flag")
			}
			if err.Error() != tt.want {
				t.Errorf("unexpected error:\ngot:  %s\nwant: %s", err.Error(), tt.want)
			}
		})
	}
}

type stubCommits struct {
	errs      []error
	calls     int
	onResolve func()
}

func (s *stubCommits) ResolveCommit(context.Context, string, string, string) (string, error) {
	if s.onResolve != nil {
		s.onResolve()
	}
	i := s.calls
	if i >= len(s.errs) {
		i = len(s.errs) - 1
	}
	s.calls++
	if s.errs[i] != nil {
		return "", s.errs[i]
	}
	return strings.Repeat("a", 40), nil
}

func TestWaitForPushedBranch(t *testing.T) {
	delays := pushVisibilityDelays
	pushVisibilityDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { pushVisibilityDelays = delays }()

	tests := []struct {
		name     string
		errs     []error
		wantCall int
	}{
		{"visible immediately", []error{nil}, 1},
		{"visible after replica lag", []error{forges.ErrNotFound, nil}, 2},
		{"never visible falls through", []error{forges.ErrNotFound}, 4}, // initial probe + 3 re-probes
		{"ref resolution unsupported skips waiting", []error{forges.ErrNotSupported}, 1},
		{"other errors stop waiting", []error{forges.ErrUnauthorized}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := &stubCommits{errs: tt.errs}
			waitForPushedBranch(context.Background(), stub, "o", "r", "feature")
			if stub.calls != tt.wantCall {
				t.Errorf("calls = %d, want %d", stub.calls, tt.wantCall)
			}
		})
	}
}

func TestFindPRForCurrentBranchChecksTheCachedRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	const (
		githubKey   = "github.com/testowner/testrepo"
		codebergKey = "codeberg.org/testowner/testrepo"
	)

	tests := []struct {
		name string
		// gitConfig lists "key value" pairs set for the feature branch.
		gitConfig [][2]string
		domain    string // target forge domain; the target repo is always testowner/testrepo
		want      int
		// wantRepo is the scope expected on the cache after the call.
		wantRepo string
	}{
		{
			name:      "number cached for the same repository is reused",
			gitConfig: [][2]string{{"forge-pr", "42"}, {"forge-pr-repo", githubKey}},
			domain:    "github.com",
			want:      42,
			wantRepo:  githubKey,
		},
		{
			name:      "repository match ignores case",
			gitConfig: [][2]string{{"forge-pr", "42"}, {"forge-pr-repo", "GitHub.com/TestOwner/TestRepo"}},
			domain:    "github.com",
			want:      42,
			wantRepo:  "GitHub.com/TestOwner/TestRepo",
		},
		{
			name:      "number cached for another host is not reused",
			gitConfig: [][2]string{{"forge-pr", "42"}, {"forge-pr-repo", githubKey}},
			domain:    "codeberg.org",
			want:      7,
			wantRepo:  codebergKey,
		},
		{
			name:      "number cached before the repository was recorded is not trusted",
			gitConfig: [][2]string{{"forge-pr", "42"}},
			domain:    "github.com",
			want:      7,
			wantRepo:  githubKey,
		},
		{
			name:      "gh pull ref is reused when the branch remote is the target",
			gitConfig: [][2]string{{"merge", "refs/pull/42/head"}, {"remote", "origin"}},
			domain:    "github.com",
			want:      42,
		},
		{
			name:      "gh pull ref is not reused when the branch remote is another repository",
			gitConfig: [][2]string{{"merge", "refs/pull/42/head"}, {"remote", "other"}},
			domain:    "github.com",
			want:      7,
			wantRepo:  githubKey,
		},
		{
			name:      "gh pull ref is not reused without a branch remote",
			gitConfig: [][2]string{{"merge", "refs/pull/42/head"}},
			domain:    "github.com",
			want:      7,
			wantRepo:  githubKey,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)

			mustGit(t, dir, "init", "-q")
			mustGit(t, dir, "config", "user.email", "test@test.com")
			mustGit(t, dir, "config", "user.name", "Test")
			mustGit(t, dir, "remote", "add", "origin", "https://github.com/testowner/testrepo.git")
			mustGit(t, dir, "remote", "add", "other", "https://codeberg.org/testowner/other.git")
			if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test"), 0644); err != nil {
				t.Fatal(err)
			}
			mustGit(t, dir, "add", "README")
			mustGit(t, dir, "commit", "-m", "init")
			mustGit(t, dir, "checkout", "-b", "feature")
			for _, kv := range tt.gitConfig {
				mustGit(t, dir, "config", "branch.feature."+kv[0], kv[1])
			}

			// The forge lookup finds PR 7; a cached number would be 42.
			mockPR := &mockPRService{
				listResult: []forges.PullRequest{
					{Number: 7, State: "open", Head: forges.PRBranch{Ref: "feature"}},
				},
			}
			f := &mockForge{prService: mockPR}

			ctx := context.Background()
			n, err := findPRForCurrentBranch(ctx, f, tt.domain, "testowner", "testrepo")
			if err != nil {
				t.Fatalf("findPRForCurrentBranch: %v", err)
			}
			if n != tt.want {
				t.Errorf("got PR %d, want %d", n, tt.want)
			}

			cached, err := git.GetCachedPR(ctx, "", "feature")
			if err != nil {
				t.Fatalf("git.GetCachedPR: %v", err)
			}
			if tt.wantRepo != "" && cached.Repo != tt.wantRepo {
				t.Errorf("cached repository = %q, want %q", cached.Repo, tt.wantRepo)
			}
		})
	}
}

func TestCachedPRIsForComparesTheFetchURL(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/owner/repo.git")
	// A fork push URL must not change which repository refs/pull/N/head names.
	mustGit(t, dir, "remote", "set-url", "--push", "origin", "git@github.com:forkowner/repo.git")
	mustGit(t, dir, "config", "branch.feature.remote", "origin")
	mustGit(t, dir, "config", "branch.feature.merge", "refs/pull/42/head")

	cached, err := git.GetCachedPR(context.Background(), "", "feature")
	if err != nil {
		t.Fatalf("GetCachedPR: %v", err)
	}
	if !cachedPRIsFor(context.Background(), cached, "github.com", "owner", "repo") {
		t.Error("a refs/pull entry for origin was rejected for the repository origin fetches from")
	}
	if cachedPRIsFor(context.Background(), cached, "github.com", "forkowner", "repo") {
		t.Error("a refs/pull entry was accepted for the push URL's repository")
	}
}

func TestPRCreatePushRemoteChoosesWhereThePushGoes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	baseDir := filepath.Join(t.TempDir(), "base.git")
	forkDir := filepath.Join(t.TempDir(), "fork.git")
	t.Chdir(dir)
	mustGit(t, "", "init", "--bare", "-q", baseDir)
	mustGit(t, "", "init", "--bare", "-q", forkDir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-q", "-m", "initial commit")
	mustGit(t, dir, "checkout", "-q", "-b", "feature")
	mustGit(t, dir, "remote", "add", "upstream", baseDir)
	mustGit(t, dir, "remote", "add", "fork", forkDir)

	prs := &mockPRService{
		createResult: &forges.PullRequest{Number: 1, HTMLURL: "https://example.com/pulls/1", Base: forges.PRBranch{Ref: "main"}},
	}
	resolve.SetTestForge(&mockForge{prService: prs, commitService: &stubCommits{errs: []error{nil}}}, "owner", "repo", "example.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("upstream")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push", "--push-remote", "fork"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr create: %v", err)
	}

	localSHA := gitOutput(t, dir, "rev-parse", "refs/heads/feature")
	if got := gitOutput(t, "", "--git-dir", forkDir, "rev-parse", "refs/heads/feature"); got != localSHA {
		t.Errorf("fork branch SHA = %q, want %q", got, localSHA)
	}
	if out, err := exec.Command("git", "--git-dir", baseDir, "rev-parse", "--verify", "-q", "refs/heads/feature").CombinedOutput(); err == nil {
		t.Errorf("the branch was also pushed to the --remote repository: %s", out)
	}
}

func TestPRCreatePushRemoteRequiresPush(t *testing.T) {
	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push-remote", "fork"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--push-remote requires --push") {
		t.Fatalf("pr create error = %v, want the --push requirement", err)
	}
}

func TestPRCreatePushRemoteUnknownRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/owner/repo.git")

	prs := &mockPRService{qualifiedHeads: true}
	resolve.SetTestForge(&mockForge{prService: prs}, "owner", "repo", "github.com")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("upstream")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push", "--push-remote", "nope"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), `no remote named "nope"`) {
		t.Fatalf("pr create error = %v, want it to name the unknown remote", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0", prs.createCalls)
	}
}

func TestHeadForPushRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/owner/repo.git")
	mustGit(t, dir, "remote", "add", "fork", "https://github.com/forkowner/repo.git")
	mustGit(t, dir, "remote", "add", "local", t.TempDir())

	tests := []struct {
		name      string
		remote    string
		head      string
		qualified bool
		want      string
	}{
		{name: "fork owner becomes the head owner", remote: "fork", head: "feature", qualified: true, want: "forkowner:feature"},
		{name: "same owner keeps the plain head", remote: "upstream", head: "feature", qualified: true, want: "feature"},
		{name: "explicit qualified head is kept", remote: "fork", head: "someone:feature", qualified: true, want: "someone:feature"},
		{name: "forge without qualified heads keeps the head", remote: "fork", head: "feature", qualified: false, want: "feature"},
		{name: "local path remote keeps the head", remote: "local", head: "feature", qualified: true, want: "feature"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := headForPushRemote(context.Background(), tt.remote, "owner", tt.head, tt.qualified)
			if err != nil {
				t.Fatalf("headForPushRemote: %v", err)
			}
			if got != tt.want {
				t.Errorf("head = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPRCreatePushRemoteFillsInTheForkOwner(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_TERMINAL_PROMPT", "0")

	dir := fillRepo(t, []string{"Feature change"})
	t.Chdir(dir)
	// Nothing listens on this port, so the push fails at once. What matters is
	// that the checks accept the fork head instead of asking for --head.
	mustGit(t, dir, "remote", "add", "upstream", "https://127.0.0.1:1/owner/repo.git")
	mustGit(t, dir, "remote", "add", "fork", "https://127.0.0.1:1/forkowner/repo.git")

	prs := &mockPRService{qualifiedHeads: true}
	resolve.SetTestForge(&mockForge{prService: prs}, "owner", "repo", "127.0.0.1:1")
	t.Cleanup(resolve.ResetTestForge)
	resolve.SetRemote("upstream")
	t.Cleanup(func() { resolve.SetRemote("origin") })

	cmd := prCreateCmd()
	cmd.SetArgs([]string{"--title", "Test PR", "--head", "feature", "--push", "--push-remote", "fork"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "pushing head branch") {
		t.Fatalf("pr create error = %v, want the push to be attempted", err)
	}
	if strings.Contains(err.Error(), "use --head") {
		t.Fatalf("pr create error = %v, want the fork owner filled in", err)
	}
	if prs.createCalls != 0 {
		t.Fatalf("Create calls = %d, want 0 after the failed push", prs.createCalls)
	}
}
