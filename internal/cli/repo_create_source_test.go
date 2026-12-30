package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	forges "github.com/git-pkgs/forge"
)

// setupSourceRepo creates a local repository with one commit on main and no
// remotes, in a directory called name.
func setupSourceRepo(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Resolve symlinks so the path matches what git reports as the toplevel.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "init", "-b", "main")
	mustGit(t, dir, "config", "user.email", "test@test.com")
	mustGit(t, dir, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "README.md")
	mustGit(t, dir, "commit", "-m", "Initial commit")
	return dir
}

// runRepoCreate runs a fresh create command, so flags from other tests
// don't leak in.
func runRepoCreate(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := repoCreateCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(args)
	return captureStdout(t, cmd.Execute)
}

func TestRepoCreateSourceAddsRemote(t *testing.T) {
	bare := setupBareRepo(t)
	repos := &capturingRepoService{createRepo: &forges.Repository{
		HTMLURL:  "https://github.com/me/my-project",
		CloneURL: bare,
	}}
	setupRepoCommandTest(t, repos)
	src := setupSourceRepo(t, "my-project")
	sub := filepath.Join(src, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	// A subdirectory resolves to the repository root.
	stdout, err := runRepoCreate(t, "--source", sub)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := strings.TrimSpace(stdout); got != "https://github.com/me/my-project" {
		t.Errorf("stdout = %q, want the repository URL only", got)
	}
	if repos.createOpts.Name != "my-project" {
		t.Errorf("name = %q, want the source directory name", repos.createOpts.Name)
	}
	if got := gitOutput(t, src, "remote", "get-url", "origin"); got != bare {
		t.Errorf("origin = %q, want %q", got, bare)
	}
	if refs := gitOutput(t, bare, "for-each-ref"); refs != "" {
		t.Errorf("nothing should be pushed without --push, got refs:\n%s", refs)
	}
}

func TestRepoCreateSourcePush(t *testing.T) {
	bare := setupBareRepo(t)
	repos := &capturingRepoService{createRepo: &forges.Repository{
		HTMLURL:  "https://github.com/me/renamed",
		CloneURL: bare,
	}}
	setupRepoCommandTest(t, repos)
	src := setupSourceRepo(t, "my-project")
	t.Chdir(src)

	if _, err := runRepoCreate(t, "renamed", "--source", ".", "--remote-name", "upstream", "--push"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if repos.createOpts.Name != "renamed" {
		t.Errorf("name = %q, want the explicit name", repos.createOpts.Name)
	}
	if got := gitOutput(t, src, "remote", "get-url", "upstream"); got != bare {
		t.Errorf("upstream = %q, want %q", got, bare)
	}
	want := gitOutput(t, src, "rev-parse", "HEAD")
	if got := gitOutput(t, bare, "rev-parse", "refs/heads/main"); got != want {
		t.Errorf("remote main = %s, want %s", got, want)
	}
	if got := gitOutput(t, src, "rev-parse", "--abbrev-ref", "main@{upstream}"); got != "upstream/main" {
		t.Errorf("tracking = %q, want upstream/main", got)
	}
}

func TestRepoCreateSourceJSONStillAddsRemote(t *testing.T) {
	bare := setupBareRepo(t)
	repos := &capturingRepoService{createRepo: &forges.Repository{
		FullName: "me/my-project",
		CloneURL: bare,
	}}
	setupRepoCommandTest(t, repos)
	flagOutput = "json"
	t.Cleanup(func() { flagOutput = "table" })
	src := setupSourceRepo(t, "my-project")

	stdout, err := runRepoCreate(t, "--source", src)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(stdout, `"me/my-project"`) {
		t.Errorf("stdout should be the repository JSON, got %q", stdout)
	}
	if got := gitOutput(t, src, "remote", "get-url", "origin"); got != bare {
		t.Errorf("origin = %q, want %q", got, bare)
	}
}

// Anything wrong locally has to be caught before the repository is created
// on the forge.
func TestRepoCreateSourceFailsBeforeCreating(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, src string)
		args    func(src string) []string
		wantErr string
	}{
		{
			name:    "not a git repository",
			args:    func(string) []string { return []string{"--source", t.TempDir()} },
			wantErr: "not a git repository",
		},
		{
			name: "remote exists",
			prepare: func(t *testing.T, src string) {
				mustGit(t, src, "remote", "add", "origin", "https://example.com/a/b.git")
			},
			args:    func(src string) []string { return []string{"--source", src} },
			wantErr: `remote "origin" already exists`,
		},
		{
			name:    "push with detached HEAD",
			prepare: func(t *testing.T, src string) { mustGit(t, src, "checkout", "--detach") },
			args:    func(src string) []string { return []string{"--source", src, "--push"} },
			wantErr: "HEAD is detached",
		},
		{
			name:    "push with no commits",
			prepare: func(t *testing.T, src string) { mustGit(t, src, "checkout", "--orphan", "empty") },
			args:    func(src string) []string { return []string{"--source", src, "--push"} },
			wantErr: "no commits",
		},
		{
			name:    "source with clone",
			args:    func(src string) []string { return []string{"--source", src, "--clone"} },
			wantErr: "mutually exclusive",
		},
		{
			name:    "source with readme",
			args:    func(src string) []string { return []string{"--source", src, "--readme"} },
			wantErr: "cannot be used with --source",
		},
		{
			name:    "push without source",
			args:    func(string) []string { return []string{"name", "--push"} },
			wantErr: "--push requires --source",
		},
		{
			name:    "remote-name without source",
			args:    func(string) []string { return []string{"name", "--remote-name", "x"} },
			wantErr: "--remote-name requires --source",
		},
		{
			name:    "no name and no source",
			args:    func(string) []string { return nil },
			wantErr: "repository name required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repos := &capturingRepoService{createRepo: &forges.Repository{CloneURL: "unused"}}
			setupRepoCommandTest(t, repos)
			src := setupSourceRepo(t, "my-project")
			if tt.prepare != nil {
				tt.prepare(t, src)
			}

			_, err := runRepoCreate(t, tt.args(src)...)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if repos.createCalled {
				t.Error("repository was created despite the error")
			}
		})
	}
}
