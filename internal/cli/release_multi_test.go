package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	forges "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/resolve"
)

// recordingReleases is a ReleaseService whose Create records its calls and
// optionally fails. The embedded mockReleaseService supplies the other methods.
type recordingReleases struct {
	mockReleaseService
	err   error
	calls []string
}

func (r *recordingReleases) Create(_ context.Context, owner, repo string, opts forges.CreateReleaseOpts) (*forges.Release, error) {
	r.calls = append(r.calls, owner+"/"+repo+"@"+opts.TagName)
	if r.err != nil {
		return nil, r.err
	}
	return &forges.Release{TagName: opts.TagName, Title: opts.Title, HTMLURL: "https://example.com/" + owner + "/" + repo + "/releases/" + opts.TagName}, nil
}

func TestCreateReleasesReportsEachRemote(t *testing.T) {
	failing := &recordingReleases{err: errors.New("boom")}
	working := &recordingReleases{}
	targets := []releaseTarget{
		{Remote: "github", Forge: &mockForge{releaseService: failing}, Owner: "acme", Repo: "tool", Domain: "github.com"},
		{Remote: "codeberg", Forge: &mockForge{releaseService: working}, Owner: "acme", Repo: "tool", Domain: "codeberg.org"},
	}

	got := createReleases(context.Background(), targets, forges.CreateReleaseOpts{TagName: "v1", Title: "v1"})

	if len(got) != 2 {
		t.Fatalf("got %d outcomes, want 2", len(got))
	}
	if got[0].Remote != "github" || got[0].Error != "boom" || got[0].Release != nil {
		t.Errorf("first outcome = %+v, want a failure for github", got[0])
	}
	if got[1].Remote != "codeberg" || got[1].Error != "" || got[1].Release == nil {
		t.Errorf("second outcome = %+v, want a release on codeberg", got[1])
	}
	if len(working.calls) != 1 {
		t.Errorf("codeberg was not attempted after github failed: calls = %v", working.calls)
	}
}

func TestReleaseOutcomesError(t *testing.T) {
	ok := releaseOutcome{Remote: "a", Release: &forges.Release{}}
	bad := releaseOutcome{Remote: "b", Error: "boom"}

	if err := releaseOutcomesError([]releaseOutcome{ok, ok}); err != nil {
		t.Errorf("all succeeded: err = %v, want nil", err)
	}
	err := releaseOutcomesError([]releaseOutcome{ok, bad})
	if err == nil || !strings.Contains(err.Error(), "1 of 2") {
		t.Errorf("one failed: err = %v, want a message naming 1 of 2", err)
	}
}

func gitRepoWithRemotes(t *testing.T, remotes [][2]string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	for _, r := range remotes {
		run("remote", "add", r[0], r[1])
	}
	t.Chdir(dir)
}

func TestResolveReleaseTargets(t *testing.T) {
	gitRepoWithRemotes(t, [][2]string{
		{"github", "https://github.com/acme/tool.git"},
		{"codeberg", "https://codeberg.org/acme/tool.git"},
		{"mirror", "https://github.com/ACME/Tool.git"},
	})

	targets, skipped, err := resolveReleaseTargets([]string{"github", "codeberg", "mirror"}, "")
	if err != nil {
		t.Fatalf("resolveReleaseTargets: %v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("got %d targets, want 2 (the mirror duplicates github): %+v", len(targets), targets)
	}
	if targets[0].Remote != "github" || targets[0].Domain != "github.com" || targets[0].Owner != "acme" || targets[0].Repo != "tool" {
		t.Errorf("first target = %+v", targets[0])
	}
	if targets[1].Remote != "codeberg" || targets[1].Domain != "codeberg.org" {
		t.Errorf("second target = %+v", targets[1])
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "mirror") || !strings.Contains(skipped[0], "github") {
		t.Errorf("skipped = %v, want one note naming mirror and github", skipped)
	}
}

func TestResolveReleaseTargetsFailsBeforePublishing(t *testing.T) {
	gitRepoWithRemotes(t, [][2]string{{"github", "https://github.com/acme/tool.git"}})

	targets, _, err := resolveReleaseTargets([]string{"github", "nope"}, "")
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v, want an error naming the unknown remote", err)
	}
	if targets != nil {
		t.Errorf("targets = %+v, want none when any remote cannot be resolved", targets)
	}
}

func TestReleaseCreateRemoteFlagRepeats(t *testing.T) {
	f := releaseCreateCmd().Flags().Lookup("remote")
	if f == nil {
		t.Fatal("expected release create to define its own --remote")
	}
	if f.Value.Type() != "stringArray" {
		t.Errorf("--remote type = %s, want stringArray so it can repeat", f.Value.Type())
	}
}

func TestReleaseCreateSingleRemoteKeepsSingleTarget(t *testing.T) {
	releases := &recordingReleases{}
	resolve.SetTestForge(&mockForge{releaseService: releases}, "acme", "tool", "example.com")
	t.Cleanup(resolve.ResetTestForge)

	cmd := releaseCreateCmd()
	cmd.SetArgs([]string{"--tag", "v1", "--remote", "github"})
	cmd.SetContext(context.Background())
	if err := cmd.Execute(); err != nil {
		t.Fatalf("release create --remote github: %v", err)
	}
	if len(releases.calls) != 1 {
		t.Errorf("calls = %v, want exactly one", releases.calls)
	}
}

func TestReleaseCreateSeveralRemotesRejectRepoFlag(t *testing.T) {
	old := flagRepo
	flagRepo = "acme/tool"
	t.Cleanup(func() { flagRepo = old })

	cmd := releaseCreateCmd()
	cmd.SetArgs([]string{"--tag", "v1", "--remote", "a", "--remote", "b"})
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("err = %v, want an error about combining --remote with --repo", err)
	}
}
