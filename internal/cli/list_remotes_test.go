package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/resolve"
)

func TestListAllRemotes(t *testing.T) {
	var calls atomic.Int32
	var empty atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.Contains(r.URL.Path, "/down/") {
			http.Error(w, "unavailable", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if empty.Load() {
			_, _ = fmt.Fprint(w, "[]")
			return
		}
		_, _ = fmt.Fprint(w, `[{"number":7,"title":"hello","tag_name":"v1","name":"hello"},{"number":8,"title":"more","tag_name":"v2"}]`)
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "forge"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "forge", "config"), []byte("["+host+"]\ntype = gitea\nscheme = http\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("FORGE_HOST", "")
	t.Setenv("FORGE_TOKEN", "")
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	t.Cleanup(resolve.UseDefaultRemote)
	gitRepoWithRemotes(t, [][2]string{
		{"broken", server.URL + "/down/tool.git"},
		{"first", server.URL + "/team/tool.git"},
		{"mirror", server.URL + "/team/tool"},
		{"other", server.URL + "/team/fork.git"},
	})
	t.Cleanup(func() { resetCmd(rootCmd); rootCmd.SetArgs(nil) })
	run := func(args ...string) (string, error) {
		resetCmd(rootCmd)
		rootCmd.SetArgs(args)
		return captureStdout(t, rootCmd.Execute)
	}
	for _, kind := range []string{"pr", "issue", "release"} {
		t.Run(kind, func(t *testing.T) {
			calls.Store(0)
			out, err := run(kind, "list", "--all-remotes", "--limit", "1", "-o", "json")
			if err == nil || !strings.Contains(err.Error(), "broken") {
				t.Fatalf("expected broken remote error, got %v", err)
			}
			var rows []struct{ Remote, Repository, Title string }
			if err := json.Unmarshal([]byte(out), &rows); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if len(rows) != 2 || rows[0].Remote != "first" || rows[0].Repository != host+"/team/tool" ||
				rows[1].Remote != "other" || rows[1].Repository != host+"/team/fork" || rows[0].Title != "hello" || calls.Load() != 3 {
				t.Fatalf("calls=%d rows=%+v", calls.Load(), rows)
			}
			for _, format := range []string{"table", "plain"} {
				out, err = run(kind, "list", "--all-remotes", "-o", format)
				if err == nil || !strings.Contains(out, "first") || !strings.Contains(out, "other") || strings.Contains(out, "mirror") ||
					(format == "table" && !strings.HasPrefix(out, "REMOTE")) || (format == "plain" && !strings.HasPrefix(out, "first\t")) {
					t.Fatalf("%s: %v %q", format, err, out)
				}
			}
			out, err = run(kind, "list", "--remote", "first", "-o", "json")
			if err != nil || strings.Contains(out, `"remote":`) || !strings.Contains(out, "hello") {
				t.Fatalf("single remote: %v %s", err, out)
			}
		})
	}

	empty.Store(true)
	out, err := run("issue", "list", "--all-remotes", "-o", "json")
	if err == nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty successful results with another remote down: %q, %v", out, err)
	}
	mustGit(t, ".", "remote", "remove", "broken")
	out, err = run("issue", "list", "--all-remotes", "-o", "json")
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("all empty: %q, %v", out, err)
	}
	for _, flag := range []string{"--web", "--remote=first", "--repo=team/tool"} {
		if _, err := run("pr", "list", "--all-remotes", flag); err == nil || !strings.Contains(err.Error(), "--all-remotes") {
			t.Errorf("expected conflict for %s, got %v", flag, err)
		}
	}
}

func TestListRepositoriesAcrossHosts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	gitRepoWithRemotes(t, [][2]string{
		{"codeberg", "https://codeberg.org/team/tool.git"},
		{"github", "git@github.com:team/tool.git"},
		{"local", t.TempDir()},
		{"mirror", "https://github.com/Team/Tool.git"},
	})
	cmd := issueListCmd()
	cmd.SetContext(t.Context())
	before := resolve.RemoteName()
	var sources []listSource
	err := listRepositories(cmd, true, func(_ forges.Forge, _, _ string, source listSource) error {
		sources = append(sources, source)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), `"local"`) {
		t.Fatalf("expected local path error, got %v", err)
	}
	want := []listSource{{"codeberg", "codeberg.org/team/tool"}, {"github", "github.com/team/tool"}}
	if !slices.Equal(sources, want) || resolve.RemoteName() != before {
		t.Fatalf("sources=%v selected=%q", sources, resolve.RemoteName())
	}
}

func TestListNoRemotes(t *testing.T) {
	gitRepoWithRemotes(t, nil)
	cmd := releaseListCmd()
	cmd.SetArgs([]string{"--all-remotes"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "no git remotes") {
		t.Fatalf("got %v", err)
	}
}
