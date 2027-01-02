package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/git-pkgs/forge"
)

type mockPRService struct {
	forges.PullRequestService
	prs          []forges.PullRequest
	t            *testing.T
	expectedHead string
}

func (m *mockPRService) List(ctx context.Context, owner, repo string, opts forges.ListPROpts) ([]forges.PullRequest, error) {
	if m.expectedHead != "" && opts.Head != m.expectedHead {
		m.t.Errorf("expected opts.Head to be %q, got %q", m.expectedHead, opts.Head)
	}
	return m.prs, nil
}

type mockForge struct {
	forges.Forge
	prService *mockPRService
}

func (m *mockForge) PullRequests() forges.PullRequestService {
	return m.prService
}

func TestGetOrFetchBaseBranch(t *testing.T) {
	// Create temporary directory
	tmpDir := t.TempDir()

	// Initialize git repo in tmpDir
	cmd := exec.Command("git", "init")
	cmd.Dir = tmpDir
	if err := cmd.Run(); err != nil {
		t.Skip("git not available, skipping test")
	}

	// We also need to configure a dummy user so git commands don't fail
	cmdName := exec.Command("git", "config", "user.name", "test")
	cmdName.Dir = tmpDir
	_ = cmdName.Run()

	cmdEmail := exec.Command("git", "config", "user.email", "test@example.com")
	cmdEmail.Dir = tmpDir
	_ = cmdEmail.Run()

	// 1. Test cached config
	// Set config for branch "feature-xyz"
	branch := "feature-xyz"
	wantBase := "main"
	cmdSet := exec.Command("git", "config", "branch.feature-xyz.forge-merge-base", wantBase)
	cmdSet.Dir = tmpDir
	if err := cmdSet.Run(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	// Pass nil Forge client since it should not be called when cached
	gotBase, err := GetOrFetchBaseBranch(ctx, nil, tmpDir, "owner", "repo", branch, false)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if gotBase != wantBase {
		t.Errorf("expected base branch %q, got %q", wantBase, gotBase)
	}

	// 2. Test fetching from forge
	// Delete the cached config first
	cmdUnset := exec.Command("git", "config", "--unset", "branch.feature-xyz.forge-merge-base")
	cmdUnset.Dir = tmpDir
	_ = cmdUnset.Run()

	mock := &mockForge{
		prService: &mockPRService{
			t:            t,
			expectedHead: branch,
			prs: []forges.PullRequest{
				{
					Number: 1,
					State:  "open",
					Head: forges.PRBranch{
						Ref: branch,
					},
					Base: forges.PRBranch{
						Ref: "develop",
					},
				},
			},
		},
	}

	gotBase, err = GetOrFetchBaseBranch(ctx, mock, tmpDir, "owner", "repo", branch, false)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if gotBase != "develop" {
		t.Errorf("expected base branch 'develop', got %q", gotBase)
	}

	// Verify it was cached in git config
	cachedVal, err := runGit(ctx, tmpDir, "config", "--get", "branch.feature-xyz.forge-merge-base")
	if err != nil {
		t.Fatalf("expected to read config, got: %v", err)
	}
	if cachedVal != "develop" {
		t.Errorf("expected cached value to be 'develop', got %q", cachedVal)
	}

	// 3. Test forceRefresh bypassing config cache
	// Reset config to 'main'
	cmdSet = exec.Command("git", "config", "branch.feature-xyz.forge-merge-base", "main")
	cmdSet.Dir = tmpDir
	if err := cmdSet.Run(); err != nil {
		t.Fatal(err)
	}

	// Calling with forceRefresh=true should bypass the "main" cache and get "develop" from mock
	gotBase, err = GetOrFetchBaseBranch(ctx, mock, tmpDir, "owner", "repo", branch, true)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if gotBase != "develop" {
		t.Errorf("expected base branch 'develop', got %q", gotBase)
	}
}

func TestGetOrFetchBaseBranchIgnoresGlobalConfig(t *testing.T) {
	dir := initGitRepo(t)
	isolateGlobalGitConfig(t)
	mustGit(t, dir, "config", "--global", "branch.feature.forge-merge-base", "main")

	mock := &mockForge{
		prService: &mockPRService{
			t:            t,
			expectedHead: "feature",
			prs: []forges.PullRequest{
				{
					Number: 1,
					State:  "open",
					Head:   forges.PRBranch{Ref: "feature"},
					Base:   forges.PRBranch{Ref: "develop"},
				},
			},
		},
	}

	got, err := GetOrFetchBaseBranch(context.Background(), mock, dir, "owner", "repo", "feature", false)
	if err != nil {
		t.Fatalf("GetOrFetchBaseBranch: %v", err)
	}
	if got != "develop" {
		t.Fatalf("GetOrFetchBaseBranch = %q, want %q", got, "develop")
	}
}

func TestCurrentBranch(t *testing.T) {
	dir := initGitRepo(t)
	mustGit(t, dir, "checkout", "-b", "feature")

	got, err := CurrentBranch(context.Background(), dir)
	if err != nil {
		t.Fatalf("CurrentBranch: %v", err)
	}
	if got != "feature" {
		t.Fatalf("CurrentBranch = %q, want %q", got, "feature")
	}
}

func TestCommitsBetween(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "initial commit")
	mustGit(t, dir, "branch", "base")
	mustGit(t, dir, "checkout", "-q", "-b", "feature")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "first subject", "-m", "first body\n\nsecond paragraph")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "second subject")
	mustGit(t, dir, "checkout", "-q", "-b", "other", "base")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "commit from other")
	mustGit(t, dir, "checkout", "-q", "feature")
	mustGit(t, dir, "merge", "-q", "--no-ff", "--no-edit", "other")
	mustGit(t, dir, "update-ref", "refs/heads/base", "refs/heads/other")

	commits, err := CommitsBetween(ctx, dir, "refs/heads/base", "refs/heads/feature")
	if err != nil {
		t.Fatalf("CommitsBetween: %v", err)
	}
	want := []Commit{
		{Subject: "first subject", Body: "first body\n\nsecond paragraph"},
		{Subject: "second subject"},
	}
	if !slices.Equal(commits, want) {
		t.Errorf("commits = %#v, want %#v", commits, want)
	}

	commits, err = CommitsBetween(ctx, dir, "refs/heads/feature", "refs/heads/feature")
	if err != nil {
		t.Fatalf("CommitsBetween with no delta: %v", err)
	}
	if len(commits) != 0 {
		t.Errorf("commits = %#v, want none", commits)
	}

	if _, err := CommitsBetween(ctx, dir, "refs/heads/missing", "refs/heads/feature"); err == nil {
		t.Error("expected error for missing base ref")
	}
}

func TestRemotes(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()
	remotes, err := Remotes(ctx, dir)
	if err != nil {
		t.Fatalf("Remotes: %v", err)
	}
	if len(remotes) != 0 {
		t.Errorf("remotes = %q, want none", remotes)
	}

	mustGit(t, dir, "remote", "add", "origin", "https://github.com/forkowner/repo.git")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/upstream/repo.git")
	remotes, err = Remotes(ctx, dir)
	if err != nil {
		t.Fatalf("Remotes: %v", err)
	}
	if want := []string{"origin", "upstream"}; !slices.Equal(remotes, want) {
		t.Errorf("remotes = %q, want %q", remotes, want)
	}

	nbspName := "team\u00a0mirror"
	mustGit(t, dir, "remote", "add", nbspName, "https://github.com/nbsp/repo.git")
	remotes, err = Remotes(ctx, dir)
	if err != nil {
		t.Fatalf("Remotes with NBSP name: %v", err)
	}
	if want := []string{"origin", nbspName, "upstream"}; !slices.Equal(remotes, want) {
		t.Errorf("remotes with NBSP = %q, want %q", remotes, want)
	}
}

func TestRefExists(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "initial commit")
	mustGit(t, dir, "branch", "present")
	if !RefExists(ctx, dir, "refs/heads/present") {
		t.Error("expected refs/heads/present to exist")
	}
	if RefExists(ctx, dir, "refs/heads/missing") {
		t.Error("expected refs/heads/missing not to exist")
	}
}

func TestPushBranch(t *testing.T) {
	dir := initGitRepo(t)
	remoteDir := filepath.Join(t.TempDir(), "remote.git")
	mustGit(t, "", "init", "--bare", "-q", remoteDir)
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-q", "-m", "initial commit")
	mustGit(t, dir, "checkout", "-q", "-b", "feature")
	mustGit(t, dir, "remote", "add", "origin", remoteDir)

	if err := PushBranch(context.Background(), dir, "origin", "feature"); err != nil {
		t.Fatalf("PushBranch: %v", err)
	}

	localSHA, err := runGit(context.Background(), dir, "rev-parse", "refs/heads/feature")
	if err != nil {
		t.Fatalf("reading local branch: %v", err)
	}
	remoteSHA, err := runGit(context.Background(), "", "--git-dir", remoteDir, "rev-parse", "refs/heads/feature")
	if err != nil {
		t.Fatalf("reading remote branch: %v", err)
	}
	if remoteSHA != localSHA {
		t.Fatalf("remote branch SHA = %q, want %q", remoteSHA, localSHA)
	}

	upstream, err := runGit(context.Background(), dir, "rev-parse", "--abbrev-ref", "feature@{upstream}")
	if err != nil {
		t.Fatalf("reading branch upstream: %v", err)
	}
	if upstream != "origin/feature" {
		t.Fatalf("branch upstream = %q, want %q", upstream, "origin/feature")
	}
}

func TestPushBranchPreservesTrackingWithSeparatePushRepo(t *testing.T) {
	dir := initGitRepo(t)
	fetchDir := filepath.Join(t.TempDir(), "upstream.git")
	pushDir := filepath.Join(t.TempDir(), "fork.git")
	mustGit(t, "", "init", "--bare", "-q", fetchDir)
	mustGit(t, "", "init", "--bare", "-q", pushDir)
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README")
	mustGit(t, dir, "commit", "-q", "-m", "initial commit")
	mustGit(t, dir, "branch", "-M", "main")
	mustGit(t, dir, "remote", "add", "origin", fetchDir)
	mustGit(t, dir, "push", "origin", "main")
	mustGit(t, dir, "checkout", "-q", "-b", "feature")
	mustGit(t, dir, "config", "branch.feature.remote", "origin")
	mustGit(t, dir, "config", "branch.feature.merge", "refs/heads/main")
	mustGit(t, dir, "remote", "set-url", "--push", "origin", pushDir)

	if err := PushBranch(context.Background(), dir, "origin", "feature"); err != nil {
		t.Fatalf("PushBranch: %v", err)
	}

	trackingRemote, err := runGit(context.Background(), dir, "config", "--get", "branch.feature.remote")
	if err != nil {
		t.Fatalf("reading tracking remote: %v", err)
	}
	trackingRef, err := runGit(context.Background(), dir, "config", "--get", "branch.feature.merge")
	if err != nil {
		t.Fatalf("reading tracking ref: %v", err)
	}
	if trackingRemote != "origin" || trackingRef != "refs/heads/main" {
		t.Fatalf("tracking = %q %q, want %q %q", trackingRemote, trackingRef, "origin", "refs/heads/main")
	}

	localSHA, err := runGit(context.Background(), dir, "rev-parse", "refs/heads/feature")
	if err != nil {
		t.Fatalf("reading local branch: %v", err)
	}
	pushSHA, err := runGit(context.Background(), "", "--git-dir", pushDir, "rev-parse", "refs/heads/feature")
	if err != nil {
		t.Fatalf("reading pushed branch: %v", err)
	}
	if pushSHA != localSHA {
		t.Fatalf("pushed branch SHA = %q, want %q", pushSHA, localSHA)
	}

	mustGit(t, dir, "fetch", "--prune", "origin")
	upstream, err := runGit(context.Background(), dir, "rev-parse", "--abbrev-ref", "feature@{upstream}")
	if err != nil {
		t.Fatalf("reading branch upstream after fetch: %v", err)
	}
	if upstream != "origin/main" {
		t.Fatalf("branch upstream after fetch = %q, want %q", upstream, "origin/main")
	}
}

func TestPushBranchErrors(t *testing.T) {
	tests := []struct {
		name   string
		remote string
		branch string
		want   string
	}{
		{name: "empty remote", branch: "feature", want: "empty remote name"},
		{name: "empty branch", remote: "origin", want: "empty branch name"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := PushBranch(context.Background(), "", tt.remote, tt.branch)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("PushBranch error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSetAndGetPRNumber(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()

	if err := SetPRNumber(ctx, dir, "feature", 42, "github.com/owner/repo"); err != nil {
		t.Fatalf("SetPRNumber: %v", err)
	}

	got, err := GetCachedPR(ctx, dir, "feature")
	if err != nil {
		t.Fatalf("GetCachedPR: %v", err)
	}
	if got.Number != 42 {
		t.Fatalf("GetCachedPR number = %d, want 42", got.Number)
	}
}

func TestSetPRNumberRejectsAnEmptyRepository(t *testing.T) {
	dir := initGitRepo(t)

	if err := SetPRNumber(context.Background(), dir, "feature", 42, ""); err == nil {
		t.Fatal("SetPRNumber with an empty repository returned nil, want an error")
	}
	if _, err := GetCachedPR(context.Background(), dir, "feature"); err == nil {
		t.Error("a rejected SetPRNumber still cached a number")
	}
}

func TestSetPRNumberRecordsTheRepository(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()

	if err := SetPRNumber(ctx, dir, "feature", 42, "github.com/owner/repo"); err != nil {
		t.Fatalf("SetPRNumber: %v", err)
	}
	got, err := GetCachedPR(ctx, dir, "feature")
	if err != nil {
		t.Fatalf("GetCachedPR: %v", err)
	}
	if got.Number != 42 || got.Repo != "github.com/owner/repo" || got.Remote != "" {
		t.Fatalf("GetCachedPR = %+v, want number 42 for github.com/owner/repo", got)
	}

	// Caching for another repository replaces the old one.
	if err := SetPRNumber(ctx, dir, "feature", 43, "github.com/other/repo"); err != nil {
		t.Fatalf("SetPRNumber: %v", err)
	}
	got, err = GetCachedPR(ctx, dir, "feature")
	if err != nil {
		t.Fatalf("GetCachedPR: %v", err)
	}
	if got.Number != 43 || got.Repo != "github.com/other/repo" {
		t.Fatalf("GetCachedPR = %+v, want number 43 for github.com/other/repo", got)
	}
}

func TestGetCachedPRGhFormatReportsTheRemote(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()

	mustGit(t, dir, "config", "branch.pr-branch.merge", "refs/pull/123/head")
	mustGit(t, dir, "config", "branch.pr-branch.remote", "upstream")

	got, err := GetCachedPR(ctx, dir, "pr-branch")
	if err != nil {
		t.Fatalf("GetCachedPR: %v", err)
	}
	if got.Number != 123 || got.Remote != "upstream" || got.Repo != "" {
		t.Fatalf("GetCachedPR = %+v, want number 123 from remote upstream", got)
	}
}

func TestCheckRemoteName(t *testing.T) {
	isolateGlobalGitConfig(t)
	for _, tt := range []struct {
		name string
		ok   bool
	}{
		{"fork", true},
		{"my-fork", true},
		{"team/fork", true},
		{"my fork", false},
		{"a..b", false},
		{"x.lock", false},
		{"a~b", false},
		{"a:b", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckRemoteName(context.Background(), tt.name)
			if tt.ok && err != nil {
				t.Errorf("CheckRemoteName(%q) = %v, want nil", tt.name, err)
			}
			if !tt.ok && err == nil {
				t.Errorf("CheckRemoteName(%q) = nil, want an error", tt.name)
			}
		})
	}
}

func TestDefaultRemoteIsLocalToTheCheckout(t *testing.T) {
	dir := initGitRepo(t)
	isolateGlobalGitConfig(t)
	ctx := context.Background()

	if got := DefaultRemote(ctx, dir); got != "" {
		t.Fatalf("DefaultRemote = %q before any choice, want empty", got)
	}

	// A global setting must not count as this checkout's choice.
	mustGit(t, dir, "config", "--global", "forge.remote", "elsewhere")
	if got := DefaultRemote(ctx, dir); got != "" {
		t.Fatalf("DefaultRemote = %q, want the global setting ignored", got)
	}

	if err := SetDefaultRemote(ctx, dir, "upstream"); err != nil {
		t.Fatalf("SetDefaultRemote: %v", err)
	}
	if got := DefaultRemote(ctx, dir); got != "upstream" {
		t.Fatalf("DefaultRemote = %q, want upstream", got)
	}

	if err := UnsetDefaultRemote(ctx, dir); err != nil {
		t.Fatalf("UnsetDefaultRemote: %v", err)
	}
	if got := DefaultRemote(ctx, dir); got != "" {
		t.Fatalf("DefaultRemote = %q after unset, want empty", got)
	}
	if err := UnsetDefaultRemote(ctx, dir); err != nil {
		t.Fatalf("UnsetDefaultRemote with nothing set: %v", err)
	}
	if err := SetDefaultRemote(ctx, dir, ""); err == nil {
		t.Fatal("expected an error for an empty remote name")
	}
}

func TestUnsetDefaultRemoteClearsEveryValue(t *testing.T) {
	dir := initGitRepo(t)
	isolateGlobalGitConfig(t)
	ctx := context.Background()
	mustGit(t, dir, "config", "--local", "--add", "forge.remote", "origin")
	mustGit(t, dir, "config", "--local", "--add", "forge.remote", "upstream")

	if err := UnsetDefaultRemote(ctx, dir); err != nil {
		t.Fatalf("UnsetDefaultRemote: %v", err)
	}
	if got := DefaultRemote(ctx, dir); got != "" {
		t.Fatalf("DefaultRemote = %q after unset, want empty even with two values set", got)
	}
}

func TestSetDefaultRemoteReplacesEveryValue(t *testing.T) {
	dir := initGitRepo(t)
	isolateGlobalGitConfig(t)
	ctx := context.Background()
	mustGit(t, dir, "config", "--local", "--add", "forge.remote", "origin")
	mustGit(t, dir, "config", "--local", "--add", "forge.remote", "fork")

	if err := SetDefaultRemote(ctx, dir, "upstream"); err != nil {
		t.Fatalf("SetDefaultRemote with two values set: %v", err)
	}
	out, err := runGit(ctx, dir, "config", "--local", "--get-all", "forge.remote")
	if err != nil {
		t.Fatalf("reading forge.remote: %v", err)
	}
	if out != "upstream" {
		t.Fatalf("forge.remote = %q, want only upstream", out)
	}
}

func TestUnsetDefaultRemoteOutsideARepoFails(t *testing.T) {
	isolateGlobalGitConfig(t)
	dir := t.TempDir()
	// The system temp dir can itself sit inside a repository.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))

	if err := UnsetDefaultRemote(context.Background(), dir); err == nil {
		t.Fatal("UnsetDefaultRemote outside a git repository returned nil, want an error")
	}
}

func TestGetCachedPRGhFormat(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()

	mustGit(t, dir, "config", "branch.pr-branch.merge", "refs/pull/123/head")

	got, err := GetCachedPR(ctx, dir, "pr-branch")
	if err != nil {
		t.Fatalf("GetCachedPR: %v", err)
	}
	if got.Number != 123 {
		t.Fatalf("GetCachedPR number = %d, want 123", got.Number)
	}
}

func TestGetCachedPRIgnoresGlobalPRNumber(t *testing.T) {
	dir := initGitRepo(t)
	isolateGlobalGitConfig(t)
	mustGit(t, dir, "config", "--global", "branch.feature.forge-pr", "99")

	if _, err := GetCachedPR(context.Background(), dir, "feature"); err == nil {
		t.Fatal("expected global forge-pr config to be ignored")
	}
}

func TestGetCachedPRIgnoresGlobalGhFormat(t *testing.T) {
	dir := initGitRepo(t)
	isolateGlobalGitConfig(t)
	mustGit(t, dir, "config", "--global", "branch.pr-branch.merge", "refs/pull/123/head")

	if _, err := GetCachedPR(context.Background(), dir, "pr-branch"); err == nil {
		t.Fatal("expected global gh-format merge config to be ignored")
	}
}

func TestGetCachedPRRejectsNonPRMergeRef(t *testing.T) {
	dir := initGitRepo(t)
	ctx := context.Background()

	mustGit(t, dir, "config", "branch.feature.merge", "refs/heads/main")

	if _, err := GetCachedPR(ctx, dir, "feature"); err == nil {
		t.Fatal("expected non-PR merge ref to be rejected")
	}
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	return dir
}

func isolateGlobalGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", t.TempDir()+"/global.gitconfig")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRefOIDMissingAndGitError(t *testing.T) {
	dir := initGitRepo(t)
	const ref = "refs/heads/topic"
	if oid, err := RefOID(t.Context(), dir, ref); oid != "" || err != nil {
		t.Fatalf("missing ref: got %q, %v", oid, err)
	}
	if _, err := RefOID(t.Context(), t.TempDir(), ref); err == nil {
		t.Error("expected an error outside a repository")
	}
}
