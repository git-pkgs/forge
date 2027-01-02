package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	forges "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/factory"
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
	mustGit(t, dir, "remote", "add", "localrel", "repos/team/project.git")
	mustGit(t, dir, "remote", "add", "rad", "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5")
	mustGit(t, dir, "remote", "add", "radauth", "rad://user:secret@host/x")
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
		"localrel\tunknown\t-\t-\tno\tno\n" +
		"origin\tgithub\tgithub.com\toctocat/hello-world\tyes\tyes\n" +
		"rad\tradicle\t-\trad:z3gqcJUoA1n9HaHKufZs5FCSGazv5\tno\tno\n" +
		"radauth\tradicle\t-\t-\tno\tno\n"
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
	if len(rows) != 7 {
		t.Fatalf("expected 7 rows, got %d: %s", len(rows), jsonOut)
	}
	origin := rows[4]
	if origin["remote"] != "origin" || origin["forge_type"] != "github" || origin["host"] != "github.com" ||
		origin["repository"] != "octocat/hello-world" || origin["default"] != true || origin["credentials"] != true {
		t.Errorf("unexpected origin row: %v", origin)
	}
	for _, i := range []int{2, 3} {
		local := rows[i]
		if local["host"] != "" || local["repository"] != "" || local["forge_type"] != "unknown" || local["credentials"] != false {
			t.Errorf("unexpected local remote row: %v", local)
		}
	}
	rad := rows[5]
	if rad["forge_type"] != "radicle" || rad["repository"] != "rad:z3gqcJUoA1n9HaHKufZs5FCSGazv5" || rad["host"] != "" {
		t.Errorf("unexpected radicle row: %v", rad)
	}
	radauth := rows[6]
	if radauth["forge_type"] != "radicle" || radauth["repository"] != "" || radauth["host"] != "" {
		t.Errorf("unexpected radicle userinfo row: %v", radauth)
	}

	for format, out := range map[string]string{"plain": plain, "table": table, "json": jsonOut} {
		for _, secret := range []string{"supersecrettoken123", "oauth2", "config-secret-token-999", "env-secret-token-888", "user:", "secret@host"} {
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

func TestRemoteListCheckoutDefaultPrecedence(t *testing.T) {
	setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
	mustGit(t, dir, "remote", "add", "fork", "git@github.com:octocat/fork.git")
	mustGit(t, dir, "config", "--local", "forge.remote", "fork")
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".forge"), []byte("[default]\nremote = origin\n"), 0644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		args     []string
		wantName string
	}{
		{name: "checkout default beats config", args: nil, wantName: "fork"},
		{name: "flag beats checkout default", args: []string{"--remote", "origin"}, wantName: "origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runRemoteList(t, "json", tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range parseRemoteListJSON(t, out) {
				want := r["remote"] == tc.wantName
				if r["default"] != want {
					t.Errorf("remote %v default = %v, want %v", r["remote"], r["default"], want)
				}
			}
		})
	}
}

func TestRemoteListLocalPathWithForgeToken(t *testing.T) {
	setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
	mustGit(t, dir, "remote", "add", "relrepo", "repos/team/project.git")
	t.Chdir(dir)
	t.Setenv("FORGE_TOKEN", "forge-wide-secret")

	out, err := runRemoteList(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range parseRemoteListJSON(t, out) {
		if r["remote"] != "relrepo" {
			continue
		}
		found = true
		if r["host"] != "" || r["repository"] != "" || r["forge_type"] != "unknown" || r["credentials"] != false {
			t.Errorf("unexpected relative local path row: %v", r)
		}
	}
	if !found {
		t.Fatalf("relrepo row missing: %s", out)
	}
	if strings.Contains(out, "forge-wide-secret") {
		t.Errorf("output leaked FORGE_TOKEN value: %s", out)
	}
}

func TestForgeTypeForDomainDefaultForges(t *testing.T) {
	setupRemoteListTestEnv(t)
	flagForgeType = ""
	defaults := factory.DefaultForges(func(string) string { return "" }, nil)
	for domain := range defaults {
		if got := forgeTypeForDomain(domain, nil); got == "" || got == string(forges.Unknown) {
			t.Errorf("forgeTypeForDomain(%q) = %q, want a known forge type", domain, got)
		}
	}
}

func TestRemoteListRemoteNameLeadingDash(t *testing.T) {
	setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
	mustGit(t, dir, "remote", "add", "--", "-backup", "https://github.com/octocat/backup.git")
	t.Chdir(dir)

	out, err := runRemoteList(t, "json", "--remote=-backup")
	if err != nil {
		t.Fatal(err)
	}
	rows := parseRemoteListJSON(t, out)
	if len(rows) != 2 || rows[0]["remote"] != "-backup" || rows[0]["repository"] != "octocat/backup" {
		t.Fatalf("unexpected rows: %s", out)
	}
	if rows[0]["default"] != true || rows[1]["default"] != false {
		t.Errorf("expected -backup marked as default and origin not: %s", out)
	}
}

func TestRemoteListNonBreakingSpaceRemoteName(t *testing.T) {
	setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "https://github.com/octocat/hello-world.git")
	mustGit(t, dir, "remote", "add", "team\u00a0mirror", "https://github.com/octocat/mirror.git")
	t.Chdir(dir)

	out, err := runRemoteList(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	rows := parseRemoteListJSON(t, out)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d: %s", len(rows), out)
	}
	var nbsp map[string]any
	for _, r := range rows {
		if r["remote"] == "team\u00a0mirror" {
			nbsp = r
		}
	}
	if nbsp == nil || nbsp["host"] != "github.com" || nbsp["repository"] != "octocat/mirror" {
		t.Errorf("unexpected non-breaking space remote row: %s", out)
	}
}

func TestRemoteListWindowsAbsoluteLocalPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows drive-letter paths require Windows filepath semantics")
	}
	setupRemoteListTestEnv(t)
	t.Setenv("FORGE_TOKEN", "forge-wide-secret")

	for _, rawURL := range []string{"C:/repos/team/project.git", `C:\repos\team\project.git`} {
		if !isLocalPathRemote(rawURL) {
			t.Errorf("isLocalPathRemote(%q) = false, want true", rawURL)
		}
		entry := buildRemoteListEntry("local", rawURL, nil, false)
		if entry.Host != "" || entry.Repository != "" || entry.ForgeType != string(forges.Unknown) || entry.Credentials {
			t.Errorf("unexpected entry for %q: %+v", rawURL, entry)
		}
	}
}

func TestRemoteListEscapesCellDelimiters(t *testing.T) {
	setupRemoteListTestEnv(t)
	dir := setupTestRepo(t, "https://github.com/owner/repo%09extra%0Aline.git")
	t.Chdir(dir)

	plain, err := runRemoteList(t, "plain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(plain, "\n") != 1 || strings.Count(plain, "\t") != 5 {
		t.Errorf("plain output lost row/column boundaries: %q", plain)
	}

	table, err := runRemoteList(t, "table")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.TrimRight(table, "\n"), "\n") != 1 {
		t.Errorf("table output spans extra lines: %q", table)
	}

	jsonOut, err := runRemoteList(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	rows := parseRemoteListJSON(t, jsonOut)
	if len(rows) != 1 || rows[0]["repository"] != "owner/repo\textra\nline" {
		t.Errorf("unexpected JSON repository value: %s", jsonOut)
	}
}
