package cli

import (
	"context"
	"os/exec"
	"testing"

	"github.com/git-pkgs/forge/internal/config"
)

func gitRepoWithBranch(t *testing.T, branch string, kv ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", t.TempDir()+"/global.gitconfig")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", branch)
	for _, name := range []string{"fork", "mine", "upstream"} {
		run("remote", "add", name, "https://example.com/"+name+"/repo.git")
	}
	for i := 0; i+1 < len(kv); i += 2 {
		run("config", kv[i], kv[i+1])
	}
	return dir
}

func TestInitialRemoteName(t *testing.T) {
	follow := &config.Config{Default: config.DefaultSection{FollowBranchRemote: true}}
	followWithDefault := &config.Config{Default: config.DefaultSection{FollowBranchRemote: true, Remote: "devrepo"}}
	noFollow := &config.Config{}

	tests := []struct {
		name       string
		cfg        *config.Config
		flagRemote string
		config     []string
		want       string
	}{
		{"opt-in follows the tracking remote", follow, "", []string{"branch.feature.remote", "fork"}, "fork"},
		{"opt-in without tracking falls back to the usual default", follow, "", nil, ""},
		{"opt-in ignores a branch tracking the local repo", follow, "", []string{"branch.feature.remote", "."}, ""},
		{"opt-in ignores a branch tracking a URL", follow, "", []string{"branch.feature.remote", "https://example.com/x/repo.git"}, ""},
		{"explicit --remote wins over the tracking remote", follow, "upstream", []string{"branch.feature.remote", "fork"}, "upstream"},
		{"configured default remote wins over the tracking remote", followWithDefault, "", []string{"branch.feature.remote", "fork"}, "devrepo"},
		{"without the opt-in the tracking remote is ignored", noFollow, "", []string{"branch.feature.remote", "fork"}, ""},
		{"nil config", nil, "", []string{"branch.feature.remote", "fork"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := gitRepoWithBranch(t, "feature", tt.config...)
			if got := initialRemoteName(context.Background(), dir, tt.cfg, tt.flagRemote); got != tt.want {
				t.Errorf("initialRemoteName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestChoosePushRemote(t *testing.T) {
	tests := []struct {
		name     string
		follow   bool
		selected string
		config   []string
		want     string
	}{
		{"opt-in uses the branch pushRemote", true, "origin", []string{"branch.feature.pushRemote", "fork"}, "fork"},
		{"opt-in uses remote.pushDefault on an untracked branch", true, "origin", []string{"remote.pushDefault", "mine"}, "mine"},
		{"opt-in pushRemote beats pushDefault and tracking", true, "origin", []string{"branch.feature.pushRemote", "fork", "remote.pushDefault", "mine", "branch.feature.remote", "upstream"}, "fork"},
		{"opt-in with nothing configured keeps the selected remote", true, "origin", nil, "origin"},
		{"without the opt-in git push settings are ignored", false, "origin", []string{"branch.feature.pushRemote", "fork"}, "origin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := gitRepoWithBranch(t, "feature", tt.config...)
			if got := choosePushRemote(context.Background(), dir, "feature", tt.follow, tt.selected); got != tt.want {
				t.Errorf("choosePushRemote() = %q, want %q", got, tt.want)
			}
		})
	}
}
