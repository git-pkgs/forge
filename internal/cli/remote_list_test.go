package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/git-pkgs/forge/internal/config"
)

var remoteListTokenEnvVars = []string{
	"FORGE_TOKEN", "GITHUB_TOKEN", "GH_TOKEN", "GITLAB_TOKEN", "GLAB_TOKEN",
	"FORGEJO_TOKEN", "GITEA_TOKEN", "CODEFLOE_TOKEN", "BITBUCKET_TOKEN",
	"TANGLED_TOKEN", "UPSTREAM_TOKEN",
}

func setupRemoteListTestEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("FORGE_HOST", "")
	for _, k := range remoteListTokenEnvVars {
		t.Setenv(k, "")
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	config.ResetCache()
	t.Cleanup(func() {
		config.ResetCache()
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
	})
	return xdg
}

func writeRemoteListUserConfig(t *testing.T, xdg, content string) {
	t.Helper()
	dir := filepath.Join(xdg, "forge")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	config.ResetCache()
}

func runRemoteList(t *testing.T, format string, extraArgs ...string) (string, error) {
	t.Helper()
	config.ResetCache()
	resetCmd(rootCmd)
	args := append([]string{"remote", "list", "--output", format}, extraArgs...)
	rootCmd.SetArgs(args)
	return captureStdout(t, rootCmd.Execute)
}

func parseRemoteListJSON(t *testing.T, out string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out)
	}
	return rows
}

func TestRemoteList(t *testing.T) {
	xdg := setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "git@github.com:octocat/hello-world.git")
	mustGit(t, dir, "remote", "add", "codeberg", "https://codeberg.org/mirror/hello-world.git")
	mustGit(t, dir, "remote", "add", "glmirror", "https://oauth2:supersecrettoken123@gitlab.example.com/team/hello-world.git")
	mustGit(t, dir, "remote", "add", "local", setupBareRepo(t))
	mustGit(t, dir, "remote", "add", "rad", "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5")
	t.Chdir(dir)

	writeRemoteListUserConfig(t, xdg, "[gitlab.example.com]\ntype = gitlab\ntoken = config-secret-token-999\n")
	t.Setenv("GITHUB_TOKEN", "env-secret-token-888")

	plain, err := runRemoteList(t, "plain")
	if err != nil {
		t.Fatal(err)
	}
	wantPlain := "codeberg\tgitea\tcodeberg.org\tmirror/hello-world\tno\tno\n" +
		"glmirror\tgitlab\tgitlab.example.com\tteam/hello-world\tno\tyes\n" +
		"local\tunknown\t-\t-\tno\tno\n" +
		"origin\tgithub\tgithub.com\toctocat/hello-world\tyes\tyes\n" +
		"rad\tradicle\t-\trad:z3gqcJUoA1n9HaHKufZs5FCSGazv5\tno\tno\n"
	if plain != wantPlain {
		t.Errorf("plain output:\n%s\nwant:\n%s", plain, wantPlain)
	}

	table, err := runRemoteList(t, "table")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(table)
	if len(fields) == 0 || fields[0] != "REMOTE" {
		t.Fatalf("unexpected table header: %s", table)
	}
	wantFields := strings.Fields("REMOTE TYPE HOST REPOSITORY DEFAULT CREDENTIALS " + strings.ReplaceAll(wantPlain, "\t", " "))
	if strings.Join(fields, " ") != strings.Join(wantFields, " ") {
		t.Errorf("table fields:\n%q\nwant:\n%q", fields, wantFields)
	}

	jsonOut, err := runRemoteList(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	rows := parseRemoteListJSON(t, jsonOut)
	if len(rows) != 5 {
		t.Fatalf("expected 5 rows, got %d: %s", len(rows), jsonOut)
	}
	origin := rows[3]
	if origin["remote"] != "origin" || origin["forge_type"] != "github" || origin["host"] != "github.com" ||
		origin["repository"] != "octocat/hello-world" || origin["default"] != true || origin["credentials"] != true {
		t.Errorf("unexpected origin row: %v", origin)
	}
	local := rows[2]
	if local["host"] != "" || local["repository"] != "" || local["forge_type"] != "unknown" || local["credentials"] != false {
		t.Errorf("unexpected local remote row: %v", local)
	}
	rad := rows[4]
	if rad["forge_type"] != "radicle" || rad["repository"] != "rad:z3gqcJUoA1n9HaHKufZs5FCSGazv5" || rad["host"] != "" {
		t.Errorf("unexpected radicle row: %v", rad)
	}

	for format, out := range map[string]string{"plain": plain, "table": table, "json": jsonOut} {
		for _, secret := range []string{"supersecrettoken123", "oauth2", "config-secret-token-999", "env-secret-token-888", "user:"} {
			if strings.Contains(out, secret) {
				t.Errorf("%s output leaked credential material %q:\n%s", format, secret, out)
			}
		}
	}
}

func TestRemoteListDefaultSelection(t *testing.T) {
	t.Run("config remote and --remote override", func(t *testing.T) {
		setupRemoteListTestEnv(t)
		dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
		mustGit(t, dir, "remote", "add", "fork", "git@github.com:octocat/fork.git")
		t.Chdir(dir)
		if err := os.WriteFile(filepath.Join(dir, ".forge"), []byte("[default]\nremote = fork\n"), 0644); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name     string
			args     []string
			wantName string
		}{
			{name: "project config", args: nil, wantName: "fork"},
			{name: "flag overrides config", args: []string{"--remote", "origin"}, wantName: "origin"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out, err := runRemoteList(t, "json", tc.args...)
				if err != nil {
					t.Fatal(err)
				}
				rows := parseRemoteListJSON(t, out)
				count := 0
				for _, r := range rows {
					if r["default"] == true {
						count++
						if r["remote"] != tc.wantName {
							t.Errorf("default remote = %v, want %s", r["remote"], tc.wantName)
						}
					}
				}
				if count != 1 {
					t.Errorf("expected exactly one default row, got %d: %s", count, out)
				}
			})
		}
	})

	t.Run("rad fallback without origin", func(t *testing.T) {
		setupRemoteListTestEnv(t)
		dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
		mustGit(t, dir, "remote", "remove", "origin")
		mustGit(t, dir, "remote", "add", "rad", "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5")
		t.Chdir(dir)

		out, err := runRemoteList(t, "json")
		if err != nil {
			t.Fatal(err)
		}
		rows := parseRemoteListJSON(t, out)
		if len(rows) != 1 || rows[0]["remote"] != "rad" || rows[0]["default"] != true {
			t.Errorf("expected rad marked as default: %s", out)
		}
	})

	t.Run("explicit missing remote marks none", func(t *testing.T) {
		setupRemoteListTestEnv(t)
		dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
		mustGit(t, dir, "remote", "add", "rad", "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5")
		t.Chdir(dir)

		out, err := runRemoteList(t, "json", "--remote", "nonexistent")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range parseRemoteListJSON(t, out) {
			if r["default"] != false {
				t.Errorf("expected no default when selected remote is missing: %s", out)
			}
		}
	})
}

func TestRemoteListCredentialsByHost(t *testing.T) {
	t.Run("domain env tokens and FORGE_TOKEN fallback", func(t *testing.T) {
		setupRemoteListTestEnv(t)
		dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
		mustGit(t, dir, "remote", "add", "gitlab", "https://gitlab.com/octocat/hello-world.git")
		mustGit(t, dir, "remote", "add", "codeberg", "https://codeberg.org/octocat/hello-world.git")
		t.Chdir(dir)
		t.Setenv("GITLAB_TOKEN", "gl-secret-111")

		byName := func() map[string]bool {
			out, err := runRemoteList(t, "json")
			if err != nil {
				t.Fatal(err)
			}
			res := make(map[string]bool)
			for _, r := range parseRemoteListJSON(t, out) {
				res[r["remote"].(string)] = r["credentials"].(bool)
				if strings.Contains(out, "gl-secret-111") || strings.Contains(out, "forge-wide-secret") {
					t.Errorf("output leaked env token: %s", out)
				}
			}
			return res
		}

		got := byName()
		if got["origin"] || !got["gitlab"] || got["codeberg"] {
			t.Errorf("unexpected credentials with GITLAB_TOKEN only: %v", got)
		}

		t.Setenv("FORGE_TOKEN", "forge-wide-secret")
		got = byName()
		if !got["origin"] || !got["gitlab"] || !got["codeberg"] {
			t.Errorf("expected FORGE_TOKEN to apply to all hosts: %v", got)
		}
	})

	t.Run("token-cmd presence is reported without running it", func(t *testing.T) {
		xdg := setupRemoteListTestEnv(t)
		dir := setupTestRepo(t, "https://gitea.example.com/owner/repo.git")
		t.Chdir(dir)
		writeRemoteListUserConfig(t, xdg, "[gitea.example.com]\ntype = forgejo\ntoken-cmd = forge-nonexistent-token-cmd-binary-9f3a\n")

		out, err := runRemoteList(t, "json")
		if err != nil {
			t.Fatal(err)
		}
		rows := parseRemoteListJSON(t, out)
		if len(rows) != 1 || rows[0]["credentials"] != true || rows[0]["forge_type"] != "forgejo" {
			t.Errorf("expected credentials from configured token-cmd without executing it: %s", out)
		}
	})
}

func TestRemoteListSSHHostMappingAndUnconfiguredType(t *testing.T) {
	xdg := setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "git@ssh.gitlab.example.com:group/sub/proj.git")
	mustGit(t, dir, "remote", "add", "selfhttp", "http://gitea.local:3000/owner/repo.git")
	mustGit(t, dir, "remote", "add", "unconfigured", "https://forge.unknown-host.example/team/repo.git")
	t.Chdir(dir)
	writeRemoteListUserConfig(t, xdg, "[gitlab.example.com]\ntype = gitlab\nssh_host = ssh.gitlab.example.com\ntoken = mapped-secret-555\n[gitea.local:3000]\ntype = forgejo\n")

	out, err := runRemoteList(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	rows := parseRemoteListJSON(t, out)
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %s", out)
	}
	origin := rows[0]
	if origin["remote"] != "origin" || origin["host"] != "gitlab.example.com" || origin["forge_type"] != "gitlab" ||
		origin["repository"] != "group/sub/proj" || origin["credentials"] != true {
		t.Errorf("unexpected ssh_host mapped origin row: %v", origin)
	}
	selfhttp := rows[1]
	if selfhttp["host"] != "gitea.local:3000" || selfhttp["forge_type"] != "forgejo" || selfhttp["repository"] != "owner/repo" || selfhttp["credentials"] != false {
		t.Errorf("unexpected http with port row: %v", selfhttp)
	}
	unconfigured := rows[2]
	if unconfigured["forge_type"] != "unknown" || unconfigured["host"] != "forge.unknown-host.example" || unconfigured["repository"] != "team/repo" || unconfigured["credentials"] != false {
		t.Errorf("unexpected unconfigured domain row: %v", unconfigured)
	}
	if strings.Contains(out, "mapped-secret-555") {
		t.Errorf("output leaked config token: %s", out)
	}
}

func TestRemoteListEmptyAndOutsideRepo(t *testing.T) {
	t.Run("no remotes prints empty JSON array", func(t *testing.T) {
		setupRemoteListTestEnv(t)
		dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
		mustGit(t, dir, "remote", "remove", "origin")
		t.Chdir(dir)
		out, err := runRemoteList(t, "json")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out) != "[]" {
			t.Errorf("expected [], got %s", out)
		}
	})

	t.Run("outside a git repository returns error", func(t *testing.T) {
		setupRemoteListTestEnv(t)
		t.Chdir(t.TempDir())
		if _, err := runRemoteList(t, "json"); err == nil {
			t.Fatal("expected error outside git repository")
		}
	})
}
