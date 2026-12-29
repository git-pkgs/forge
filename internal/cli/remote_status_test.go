package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/git-pkgs/forge/internal/config"
)

func runRemoteStatus(t *testing.T, format string) (string, error) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.ResetCache()
	resetCmd(rootCmd)
	defer func() {
		config.ResetCache()
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
	}()
	rootCmd.SetArgs([]string{"remote", "status", "--output", format})
	return captureStdout(t, rootCmd.Execute)
}

func TestRemoteStatus(t *testing.T) {
	dir := setupTestRepo(t, "https://example.com/owner/repo.git")
	t.Chdir(dir)
	for _, name := range []string{"fork", "mirror", "missing", "upstream"} {
		mustGit(t, dir, "remote", "add", name, "https://example.com/"+name+"/repo.git")
	}

	// The fork has one independent commit. The current branch is two
	// commits ahead of origin, and the mirror is up to date.
	mustGit(t, dir, "commit", "--allow-empty", "-m", "fork only")
	mustGit(t, dir, "config", "remote.fork.fetch", "+refs/heads/*:refs/remotes/custom/*")
	mustGit(t, dir, "update-ref", "refs/remotes/custom/topic/fix", "HEAD")
	mustGit(t, dir, "checkout", "-b", "topic/fix", "HEAD^")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/topic/fix", "HEAD")
	mustGit(t, dir, "commit", "--allow-empty", "-m", "local 1")
	mustGit(t, dir, "commit", "--allow-empty", "-m", "local 2")
	mustGit(t, dir, "update-ref", "refs/remotes/mirror/topic/fix", "HEAD")
	mustGit(t, dir, "checkout", "--detach")
	mustGit(t, dir, "commit", "--allow-empty", "-m", "upstream only")
	mustGit(t, dir, "update-ref", "refs/remotes/upstream/topic/fix", "HEAD")
	mustGit(t, dir, "checkout", "topic/fix")
	// A local branch of the same short name isn't a tracking ref.
	mustGit(t, dir, "branch", "missing/topic/fix")

	plain, err := runRemoteStatus(t, "plain")
	if err != nil {
		t.Fatal(err)
	}
	want := "fork\ttopic/fix\t2\t1\tlocal tracking ref\n" +
		"mirror\ttopic/fix\t0\t0\tlocal tracking ref\n" +
		"missing\ttopic/fix\t-\t-\tmissing local ref\n" +
		"origin\ttopic/fix\t2\t0\tlocal tracking ref\n" +
		"upstream\ttopic/fix\t0\t1\tlocal tracking ref\n"
	if plain != want {
		t.Errorf("plain status:\n%swant:\n%s", plain, want)
	}

	table, err := runRemoteStatus(t, "table")
	if err != nil {
		t.Fatal(err)
	}
	wantTable := "REMOTE BRANCH AHEAD BEHIND SOURCE " + strings.Join(strings.Fields(want), " ")
	if got := strings.Join(strings.Fields(table), " "); got != wantTable {
		t.Errorf("unexpected table:\n%s", table)
	}

	out, err := runRemoteStatus(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("expected one row per remote, got %s", out)
	}
	fork, mirror, missing := rows[0], rows[1], rows[2]
	if fork["remote"] != "fork" || fork["branch"] != "topic/fix" ||
		fork["local_ref"] != "refs/remotes/custom/topic/fix" || fork["ahead"] != 2.0 || fork["behind"] != 1.0 {
		t.Errorf("wrong comparison for fork: %v", fork)
	}
	if mirror["missing"] != false || mirror["ahead"] != 0.0 || mirror["behind"] != 0.0 {
		t.Errorf("expected an up-to-date mirror: %v", mirror)
	}
	ahead, hasAhead := missing["ahead"]
	behind, hasBehind := missing["behind"]
	if missing["missing"] != true || !hasAhead || ahead != nil || !hasBehind || behind != nil {
		t.Errorf("expected missing ref without counts: %v", missing)
	}
}

func TestRemoteStatusUnmappedBranch(t *testing.T) {
	dir := setupTestRepo(t, "https://example.com/owner/repo.git")
	t.Chdir(dir)
	mustGit(t, dir, "checkout", "-b", "topic")
	mustGit(t, dir, "config", "--unset-all", "remote.origin.fetch")
	mustGit(t, dir, "remote", "add", "fork", "https://example.com/fork/repo.git")
	mustGit(t, dir, "config", "--add", "remote.fork.fetch", "^refs/heads/topic")
	// Stale refs must not count if a fetch would no longer update them.
	for _, name := range []string{"origin", "fork"} {
		mustGit(t, dir, "update-ref", "refs/remotes/"+name+"/topic", "HEAD")
	}
	out, err := runRemoteStatus(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("expected two remote statuses, got %s (%v)", out, err)
	}
	for _, row := range rows {
		if row["missing"] != true || row["local_ref"] != "" {
			t.Errorf("unmapped branch used a stale ref: %v", row)
		}
	}
}

func TestRemoteStatusNoRemotes(t *testing.T) {
	dir := setupTestRepo(t, "https://example.com/owner/repo.git")
	mustGit(t, dir, "remote", "remove", "origin")
	t.Chdir(dir)
	out, err := runRemoteStatus(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("expected an empty array, got %s", out)
	}
}

func TestRemoteStatusNeedsCurrentBranch(t *testing.T) {
	t.Run("detached", func(t *testing.T) {
		dir := setupTestRepo(t, "https://example.com/owner/repo.git")
		mustGit(t, dir, "checkout", "--detach")
		t.Chdir(dir)
		if _, err := runRemoteStatus(t, "table"); err == nil || !strings.Contains(err.Error(), "detached") {
			t.Errorf("expected detached HEAD error, got %v", err)
		}
	})
	t.Run("unborn", func(t *testing.T) {
		t.Chdir(t.TempDir())
		mustGit(t, "", "init")
		if _, err := runRemoteStatus(t, "table"); err == nil || !strings.Contains(err.Error(), "no commits") {
			t.Errorf("expected no commits error, got %v", err)
		}
	})
}
