package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	forges "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/resolve"
)

func TestRepoCmd(t *testing.T) {
	// Test that the repo command is registered and has the expected subcommands
	cmd := repoCmd
	if cmd.Use != "repo" {
		t.Errorf("expected Use=repo, got %s", cmd.Use)
	}

	subcommands := cmd.Commands()
	want := map[string]bool{
		"view":   false,
		"list":   false,
		"create": false,
		"edit":   false,
		"delete": false,
		"fork":   false,
		"clone":  false,
		"search": false,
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

func TestRootCmd(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetArgs([]string{"--help"})

	err := rootCmd.Execute()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !bytes.Contains(buf.Bytes(), []byte("forge")) {
		t.Error("help output should mention forge")
	}
}

func TestRepoCreateMutuallyExclusiveVisibility(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"repo", "create", "test-repo", "--private", "--public"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for conflicting visibility flags")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("expected 'mutually exclusive' in error, got: %s", err)
	}
}

func TestRepoEditMutuallyExclusiveVisibility(t *testing.T) {
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"repo", "edit", "owner/repo", "--private", "--public"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for conflicting visibility flags")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("expected 'mutually exclusive' in error, got: %s", err)
	}
}

func TestRepoListLimitCapsTotalResults(t *testing.T) {
	repos := &capturingRepoService{listRepos: testRepositories(10)}
	setupRepoCommandTest(t, repos)

	cmd := repoListCmd()
	cmd.SetArgs([]string{"octocat", "--limit", "7"})
	stdout, err := captureStdout(t, cmd.Execute)
	if err != nil {
		t.Fatalf("repo list: %v", err)
	}

	if !repos.listCalled {
		t.Fatal("expected Repos().List to be called")
	}
	if repos.listOwner != "octocat" {
		t.Fatalf("owner = %q, want octocat", repos.listOwner)
	}
	if repos.listOpts.Limit != 7 {
		t.Fatalf("Limit = %d, want 7", repos.listOpts.Limit)
	}
	if repos.listOpts.PerPage != 0 {
		t.Fatalf("PerPage = %d, want 0", repos.listOpts.PerPage)
	}
	assertOutputLineCount(t, stdout, 7)
}

func TestRepoSearchLimitCapsTotalResults(t *testing.T) {
	repos := &capturingRepoService{searchRepos: testRepositories(10)}
	setupRepoCommandTest(t, repos)

	cmd := repoSearchCmd()
	cmd.SetArgs([]string{"terminal", "--limit", "5", "--sort", "stars", "--order", "desc"})
	stdout, err := captureStdout(t, cmd.Execute)
	if err != nil {
		t.Fatalf("repo search: %v", err)
	}

	if !repos.searchCalled {
		t.Fatal("expected Repos().Search to be called")
	}
	if repos.searchOpts.Query != "terminal" {
		t.Fatalf("Query = %q, want terminal", repos.searchOpts.Query)
	}
	if repos.searchOpts.Sort != "stars" {
		t.Fatalf("Sort = %q, want stars", repos.searchOpts.Sort)
	}
	if repos.searchOpts.Order != "desc" {
		t.Fatalf("Order = %q, want desc", repos.searchOpts.Order)
	}
	if repos.searchOpts.Limit != 5 {
		t.Fatalf("Limit = %d, want 5", repos.searchOpts.Limit)
	}
	if repos.searchOpts.PerPage != 5 {
		t.Fatalf("PerPage = %d, want 5", repos.searchOpts.PerPage)
	}
	assertOutputLineCount(t, stdout, 5)
}

func TestDomainFromFlags(t *testing.T) {
	t.Chdir(t.TempDir())

	tests := []struct {
		forgeType string
		want      string
	}{
		{"", "github.com"},
		{"github", "github.com"},
		{"gitlab", "gitlab.com"},
		{"gitea", "codeberg.org"},
		{"forgejo", "codeberg.org"},
		{"bitbucket", "bitbucket.org"},
		{"gerrit", ""},
		{"tangled", "tangled.org"},
	}

	for _, tt := range tests {
		flagForgeType = tt.forgeType
		got := domainFromFlags()
		if got != tt.want {
			t.Errorf("forgeType=%q: want %q, got %q", tt.forgeType, tt.want, got)
		}
	}
	flagForgeType = "" // reset
}

func TestGitCloneArgs(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		dest     string
		gitFlags []string
		want     []string
	}{
		{
			name: "https url",
			url:  "https://github.com/owner/repo.git",
			want: []string{"clone", "--", "https://github.com/owner/repo.git"},
		},
		{
			name: "ssh url",
			url:  "git@github.com:owner/repo.git",
			want: []string{"clone", "--", "git@github.com:owner/repo.git"},
		},
		{
			name: "url that looks like a git option",
			url:  "--upload-pack=evil",
			want: []string{"clone", "--", "--upload-pack=evil"},
		},
		{
			name: "with destination",
			url:  "https://github.com/owner/repo.git",
			dest: "myrepo",
			want: []string{"clone", "--", "https://github.com/owner/repo.git", "myrepo"},
		},
		{
			name:     "with git flags",
			url:      "https://github.com/owner/repo.git",
			gitFlags: []string{"--depth", "1"},
			want:     []string{"clone", "--depth", "1", "--", "https://github.com/owner/repo.git"},
		},
		{
			name:     "with destination and git flags",
			url:      "https://github.com/owner/repo.git",
			dest:     "myrepo",
			gitFlags: []string{"--bare"},
			want:     []string{"clone", "--bare", "--", "https://github.com/owner/repo.git", "myrepo"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gitCloneArgs(tt.url, tt.dest, tt.gitFlags)
			if !slices.Equal(got, tt.want) {
				t.Errorf("gitCloneArgs(%q, %q, %v) = %v, want %v", tt.url, tt.dest, tt.gitFlags, got, tt.want)
			}

			// The url must appear after the -- separator so git cannot
			// parse a server-supplied CloneURL as an option.
			sep := slices.Index(got, "--")
			urlIdx := slices.Index(got, tt.url)
			if sep == -1 {
				t.Fatal("expected -- separator in argv")
			}
			if urlIdx <= sep {
				t.Errorf("url at index %d is not after -- at index %d", urlIdx, sep)
			}
		})
	}
}

func setupRepoCommandTest(t *testing.T, repos *capturingRepoService) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FORGE_HOST", "")
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	flagRepo = ""
	flagForgeType = ""
	flagHost = ""
	flagOutput = "plain"
	flagRemote = ""

	resolve.SetTestForge(&mockForge{repoService: repos}, "", "", "github.com")
	t.Cleanup(resolve.ResetTestForge)
}

type capturingRepoService struct {
	listCalled   bool
	listOwner    string
	listOpts     forges.ListRepoOpts
	listRepos    []forges.Repository
	searchCalled bool
	searchOpts   forges.SearchRepoOpts
	searchRepos  []forges.Repository
}

func (m *capturingRepoService) Get(_ context.Context, _, _ string) (*forges.Repository, error) {
	return nil, nil
}

func (m *capturingRepoService) List(_ context.Context, owner string, opts forges.ListRepoOpts) ([]forges.Repository, error) {
	m.listCalled = true
	m.listOwner = owner
	m.listOpts = opts
	return m.listRepos, nil
}

func (m *capturingRepoService) Create(_ context.Context, _ forges.CreateRepoOpts) (*forges.Repository, error) {
	return nil, nil
}

func (m *capturingRepoService) Edit(_ context.Context, _, _ string, _ forges.EditRepoOpts) (*forges.Repository, error) {
	return nil, nil
}

func (m *capturingRepoService) Delete(_ context.Context, _, _ string) error {
	return nil
}

func (m *capturingRepoService) Fork(_ context.Context, _, _ string, _ forges.ForkRepoOpts) (*forges.Repository, error) {
	return nil, nil
}

func (m *capturingRepoService) ListForks(_ context.Context, _, _ string, _ forges.ListForksOpts) ([]forges.Repository, error) {
	return nil, nil
}

func (m *capturingRepoService) ListTags(_ context.Context, _, _ string) ([]forges.Tag, error) {
	return nil, nil
}

func (m *capturingRepoService) ListContributors(_ context.Context, _, _ string) ([]forges.Contributor, error) {
	return nil, nil
}

func (m *capturingRepoService) Search(_ context.Context, opts forges.SearchRepoOpts) ([]forges.Repository, error) {
	m.searchCalled = true
	m.searchOpts = opts
	return m.searchRepos, nil
}

func testRepositories(count int) []forges.Repository {
	repos := make([]forges.Repository, count)
	for i := range repos {
		repos[i] = forges.Repository{FullName: fmt.Sprintf("octocat/repo-%02d", i+1)}
	}
	return repos
}

func captureStdout(t *testing.T, run func() error) (string, error) {
	t.Helper()

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating stdout pipe: %v", err)
	}
	os.Stdout = w

	runErr := run()
	closeErr := w.Close()
	os.Stdout = oldStdout

	out, readErr := io.ReadAll(r)
	if err := r.Close(); err != nil {
		t.Fatalf("closing stdout reader: %v", err)
	}
	if closeErr != nil {
		t.Fatalf("closing stdout writer: %v", closeErr)
	}
	if readErr != nil {
		t.Fatalf("reading stdout: %v", readErr)
	}
	return string(out), runErr
}

func assertOutputLineCount(t *testing.T, stdout string, want int) {
	t.Helper()

	got := 0
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		if line != "" {
			got++
		}
	}
	if got != want {
		t.Fatalf("printed %d lines, want %d; stdout:\n%s", got, want, stdout)
	}
}

func (m *capturingRepoService) SettingsURL(repoHTMLURL string) string {
	return repoHTMLURL + "/settings"
}

func (m *capturingRepoService) WikiURL(repoHTMLURL string) string {
	return repoHTMLURL + "/wiki"
}

func (m *capturingRepoService) ActionsURL(repoHTMLURL string) string {
	return repoHTMLURL + "/actions"
}

func (m *capturingRepoService) ReleasesURL(repoHTMLURL string) string {
	return repoHTMLURL + "/releases"
}

func (m *capturingRepoService) BlobURL(repoHTMLURL, ref, path string) string {
	return repoHTMLURL + "/blob/" + ref + "/" + path
}

type forkRepoService struct {
	forges.RepoService
	forkCalls int
	result    *forges.Repository
}

func (m *forkRepoService) Fork(_ context.Context, _, _ string, _ forges.ForkRepoOpts) (*forges.Repository, error) {
	m.forkCalls++
	return m.result, nil
}

func newForkTest(t *testing.T, gitProtocol string) (*forkRepoService, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")

	dir := t.TempDir()
	// Never let git find a repository above the test directories: the
	// system temp dir can sit inside one, and these tests add remotes.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/owner/repo.git")
	t.Chdir(dir)

	configHome := t.TempDir()
	if gitProtocol != "" {
		if err := os.MkdirAll(filepath.Join(configHome, "forge"), 0o700); err != nil {
			t.Fatal(err)
		}
		contents := "[default]\ngit_protocol = " + gitProtocol + "\n"
		if err := os.WriteFile(filepath.Join(configHome, "forge", "config"), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("FORGE_HOST", "")
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	svc := &forkRepoService{result: &forges.Repository{
		HTMLURL:  "https://github.com/me/repo",
		CloneURL: "https://github.com/me/repo.git",
		SSHURL:   "git@github.com:me/repo.git",
	}}
	resolve.SetTestForge(&mockForge{repoService: svc}, "owner", "repo", "github.com")
	t.Cleanup(resolve.ResetTestForge)
	flagOutput = "plain"
	t.Cleanup(func() { flagOutput = "table" })
	return svc, dir
}

func runForkCmd(t *testing.T, args ...string) error {
	t.Helper()
	resetCmd(rootCmd)
	t.Cleanup(func() {
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
	rootCmd.SetOut(io.Discard)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs(append([]string{"repo", "fork", "owner/repo"}, args...))
	_, err := captureStdout(t, rootCmd.Execute)
	return err
}

func TestRepoForkAddRemote(t *testing.T) {
	svc, dir := newForkTest(t, "")

	if err := runForkCmd(t, "--add-remote", "fork"); err != nil {
		t.Fatalf("repo fork --add-remote: %v", err)
	}
	if svc.forkCalls != 1 {
		t.Errorf("Fork calls = %d, want 1", svc.forkCalls)
	}
	if got := gitOutput(t, dir, "remote", "get-url", "fork"); got != "https://github.com/me/repo.git" {
		t.Errorf("fork remote = %q, want the https clone URL", got)
	}
	if got := gitOutput(t, dir, "remote", "get-url", "origin"); got != "https://github.com/owner/repo.git" {
		t.Errorf("origin = %q, want it left alone", got)
	}
}

func TestRepoForkAddRemoteUsesTheConfiguredProtocol(t *testing.T) {
	_, dir := newForkTest(t, "ssh")

	if err := runForkCmd(t, "--add-remote", "fork"); err != nil {
		t.Fatalf("repo fork --add-remote: %v", err)
	}
	if got := gitOutput(t, dir, "remote", "get-url", "fork"); got != "git@github.com:me/repo.git" {
		t.Errorf("fork remote = %q, want the ssh URL", got)
	}
}

func TestRepoForkWithoutAddRemoteAddsNothing(t *testing.T) {
	svc, dir := newForkTest(t, "")

	if err := runForkCmd(t); err != nil {
		t.Fatalf("repo fork: %v", err)
	}
	if svc.forkCalls != 1 {
		t.Errorf("Fork calls = %d, want 1", svc.forkCalls)
	}
	if got := gitOutput(t, dir, "remote"); got != "origin" {
		t.Errorf("remotes = %q, want only origin", got)
	}
}

func TestRepoForkAddRemoteChecksTheNameBeforeForking(t *testing.T) {
	for _, tt := range []struct{ name, remote, want string }{
		{name: "existing remote", remote: "origin", want: `remote "origin" already exists`},
		{name: "empty name", remote: "", want: "must not be empty"},
		{name: "option-like name", remote: "-f", want: "must not start with"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, dir := newForkTest(t, "")
			err := runForkCmd(t, "--add-remote", tt.remote)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
			if svc.forkCalls != 0 {
				t.Errorf("Fork calls = %d, want 0: the fork must not be requested", svc.forkCalls)
			}
			if got := gitOutput(t, dir, "remote", "get-url", "origin"); got != "https://github.com/owner/repo.git" {
				t.Errorf("origin = %q, want it left alone", got)
			}
		})
	}
}

func TestRepoForkAddRemoteOutsideARepository(t *testing.T) {
	svc, _ := newForkTest(t, "")
	t.Chdir(t.TempDir())

	err := runForkCmd(t, "--add-remote", "fork")
	if err == nil || !strings.Contains(err.Error(), "git repository") {
		t.Fatalf("error = %v, want it to say a git repository is needed", err)
	}
	if svc.forkCalls != 0 {
		t.Errorf("Fork calls = %d, want 0", svc.forkCalls)
	}
}

func TestRepoForkAddRemoteExcludesClone(t *testing.T) {
	svc, _ := newForkTest(t, "")
	if err := runForkCmd(t, "--clone", "--add-remote", "fork"); err == nil {
		t.Fatal("expected an error when --clone and --add-remote are both given")
	}
	if svc.forkCalls != 0 {
		t.Errorf("Fork calls = %d, want 0", svc.forkCalls)
	}
}

func TestRepoForkAddRemoteWithJSONOutput(t *testing.T) {
	_, dir := newForkTest(t, "")
	if err := runForkCmd(t, "--output", "json", "--add-remote", "fork"); err != nil {
		t.Fatalf("repo fork --output json --add-remote: %v", err)
	}
	if got := gitOutput(t, dir, "remote", "get-url", "fork"); got != "https://github.com/me/repo.git" {
		t.Errorf("fork remote = %q, want it added with JSON output too", got)
	}
}

func TestRepoForkAddRemoteReportsTheForkWhenItCannotBeAdded(t *testing.T) {
	svc, dir := newForkTest(t, "")
	svc.result = &forges.Repository{HTMLURL: "https://github.com/me/repo"}

	err := runForkCmd(t, "--add-remote", "fork")
	if err == nil || !strings.Contains(err.Error(), "https://github.com/me/repo") {
		t.Fatalf("error = %v, want it to give the fork's URL", err)
	}
	if got := gitOutput(t, dir, "remote"); got != "origin" {
		t.Errorf("remotes = %q, want only origin", got)
	}
}

type createRepoService struct {
	forges.RepoService
	createCalls int
	createOpts  forges.CreateRepoOpts
	result      *forges.Repository
}

func (m *createRepoService) Create(_ context.Context, opts forges.CreateRepoOpts) (*forges.Repository, error) {
	m.createCalls++
	m.createOpts = opts
	return m.result, nil
}

// newCreateTest makes a checkout on branch main with one commit, an origin
// that main tracks, and a bare repository standing in for the new one.
func newCreateTest(t *testing.T) (svc *createRepoService, checkout, originDir, newDir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")

	root := t.TempDir()
	// Never let git find a repository above the test directories: the
	// system temp dir can sit inside one, and these tests add remotes.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	originDir = filepath.Join(root, "origin.git")
	newDir = filepath.Join(root, "new.git")
	checkout = filepath.Join(root, "checkout")
	mustGit(t, "", "init", "--bare", "-q", originDir)
	mustGit(t, "", "init", "--bare", "-q", newDir)
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, checkout, "init", "-q", "-b", "main")
	mustGit(t, checkout, "config", "user.email", "test@test.com")
	mustGit(t, checkout, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(checkout, "README"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, checkout, "add", "README")
	mustGit(t, checkout, "commit", "-q", "-m", "initial")
	mustGit(t, checkout, "remote", "add", "origin", originDir)
	mustGit(t, checkout, "push", "-q", "origin", "main")
	mustGit(t, checkout, "branch", "--set-upstream-to=origin/main")
	t.Chdir(checkout)

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FORGE_HOST", "")
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	svc = &createRepoService{result: &forges.Repository{
		HTMLURL:  "https://codeberg.org/me/example",
		CloneURL: newDir,
	}}
	resolve.SetTestForge(&mockForge{repoService: svc}, "", "", "")
	t.Cleanup(resolve.ResetTestForge)
	flagOutput = "plain"
	t.Cleanup(func() { flagOutput = "table" })
	return svc, checkout, originDir, newDir
}

func runCreateCmd(t *testing.T, args ...string) error {
	t.Helper()
	resetCmd(rootCmd)
	t.Cleanup(func() {
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
	rootCmd.SetOut(io.Discard)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs(append([]string{"repo", "create", "example"}, args...))
	_, err := captureStdout(t, rootCmd.Execute)
	return err
}

func refExists(dir, ref string) bool {
	return exec.Command("git", "--git-dir", dir, "rev-parse", "--verify", "-q", ref).Run() == nil
}

func TestRepoCreateAddRemote(t *testing.T) {
	svc, checkout, _, newDir := newCreateTest(t)

	if err := runCreateCmd(t, "--add-remote", "codeberg"); err != nil {
		t.Fatalf("repo create --add-remote: %v", err)
	}
	if svc.createCalls != 1 || svc.createOpts.Name != "example" {
		t.Errorf("Create calls = %d with name %q, want 1 call for example", svc.createCalls, svc.createOpts.Name)
	}
	if got := gitOutput(t, checkout, "remote", "get-url", "codeberg"); got != newDir {
		t.Errorf("codeberg remote = %q, want %q", got, newDir)
	}
	if refExists(newDir, "refs/heads/main") {
		t.Error("the branch was pushed without --push")
	}
}

func TestRepoCreateAddRemoteAndPush(t *testing.T) {
	_, checkout, originDir, newDir := newCreateTest(t)
	originBefore := gitOutput(t, "", "--git-dir", originDir, "rev-parse", "refs/heads/main")

	if err := runCreateCmd(t, "--add-remote", "codeberg", "--push"); err != nil {
		t.Fatalf("repo create --add-remote --push: %v", err)
	}
	local := gitOutput(t, checkout, "rev-parse", "refs/heads/main")
	if got := gitOutput(t, "", "--git-dir", newDir, "rev-parse", "refs/heads/main"); got != local {
		t.Errorf("new repository main = %q, want %q", got, local)
	}

	// origin and what main tracks stay as they were.
	if got := gitOutput(t, "", "--git-dir", originDir, "rev-parse", "refs/heads/main"); got != originBefore {
		t.Errorf("origin main = %q, want it untouched (%q)", got, originBefore)
	}
	if got := gitOutput(t, checkout, "config", "branch.main.remote"); got != "origin" {
		t.Errorf("branch.main.remote = %q, want origin kept", got)
	}
	if got := gitOutput(t, checkout, "remote", "get-url", "origin"); got != originDir {
		t.Errorf("origin = %q, want it left alone", got)
	}
}

func TestRepoCreateAddRemoteChecksBeforeCreating(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, checkout string)
		args  []string
		want  string
	}{
		{name: "existing remote", args: []string{"--add-remote", "origin"}, want: `remote "origin" already exists`},
		{name: "empty name", args: []string{"--add-remote", ""}, want: "must not be empty"},
		{name: "option-like name", args: []string{"--add-remote", "-f"}, want: "must not start with"},
		{name: "push without add-remote", args: []string{"--push"}, want: "--push needs --add-remote"},
		{name: "clone with add-remote", args: []string{"--add-remote", "codeberg", "--clone"}, want: "none of the others can be"},
		{name: "push with init", args: []string{"--add-remote", "codeberg", "--push", "--init"}, want: "--push can't be combined with --init"},
		{name: "push with readme", args: []string{"--add-remote", "codeberg", "--push", "--readme"}, want: "--push can't be combined with --readme"},
		{name: "push with license", args: []string{"--add-remote", "codeberg", "--push", "--license", "MIT"}, want: "--push can't be combined with --license"},
		{name: "push with gitignore", args: []string{"--add-remote", "codeberg", "--push", "--gitignore", "Go"}, want: "--push can't be combined with --gitignore"},
		{
			name: "push on a detached head",
			setup: func(t *testing.T, checkout string) {
				mustGit(t, checkout, "checkout", "-q", "--detach")
			},
			args: []string{"--add-remote", "codeberg", "--push"},
			want: "not on a branch",
		},
		{
			name: "push with no commits",
			setup: func(t *testing.T, checkout string) {
				mustGit(t, checkout, "checkout", "-q", "--orphan", "empty")
			},
			args: []string{"--add-remote", "codeberg", "--push"},
			want: "no commits",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, checkout, _, _ := newCreateTest(t)
			if tt.setup != nil {
				tt.setup(t, checkout)
			}
			err := runCreateCmd(t, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
			if svc.createCalls != 0 {
				t.Errorf("Create calls = %d, want 0: nothing may be created", svc.createCalls)
			}
		})
	}
}

func TestRepoCreateAddRemoteOutsideARepository(t *testing.T) {
	svc, _, _, _ := newCreateTest(t)
	t.Chdir(t.TempDir())

	err := runCreateCmd(t, "--add-remote", "codeberg")
	if err == nil || !strings.Contains(err.Error(), "git repository") {
		t.Fatalf("error = %v, want it to say a git repository is needed", err)
	}
	if svc.createCalls != 0 {
		t.Errorf("Create calls = %d, want 0", svc.createCalls)
	}
}

func TestRepoCreateAddRemoteWithJSONOutput(t *testing.T) {
	_, checkout, _, newDir := newCreateTest(t)
	if err := runCreateCmd(t, "--output", "json", "--add-remote", "codeberg", "--push"); err != nil {
		t.Fatalf("repo create --output json: %v", err)
	}
	if got := gitOutput(t, checkout, "remote", "get-url", "codeberg"); got != newDir {
		t.Errorf("codeberg remote = %q, want it added with JSON output too", got)
	}
	if !refExists(newDir, "refs/heads/main") {
		t.Error("the branch was not pushed with JSON output")
	}
}

func TestRepoCreateReportsTheRepositoryWhenThePushFails(t *testing.T) {
	svc, checkout, _, _ := newCreateTest(t)
	svc.result = &forges.Repository{
		HTMLURL:  "https://codeberg.org/me/example",
		CloneURL: filepath.Join(t.TempDir(), "missing.git"),
	}

	err := runCreateCmd(t, "--add-remote", "codeberg", "--push")
	if err == nil || !strings.Contains(err.Error(), "https://codeberg.org/me/example") {
		t.Fatalf("error = %v, want it to give the new repository's URL", err)
	}
	if got := gitOutput(t, checkout, "remote"); !strings.Contains(got, "codeberg") {
		t.Errorf("remotes = %q, want the remote kept so the push can be retried", got)
	}
}
