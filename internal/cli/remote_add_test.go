package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	forges "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/resolve"
)

type stubRepoGetter struct {
	capturingRepoService
	repo *forges.Repository
	err  error
}

func (s *stubRepoGetter) Get(_ context.Context, _, _ string) (*forges.Repository, error) {
	return s.repo, s.err
}

func runRemoteAdd(t *testing.T, cfg string, args ...string) (string, error) {
	t.Helper()
	configHome := t.TempDir()
	if cfg != "" {
		cfgDir := filepath.Join(configHome, "forge")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("FORGE_HOST", "")
	config.ResetCache()
	resetCmd(rootCmd)
	t.Cleanup(func() {
		config.ResetCache()
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
	})
	rootCmd.SetArgs(append([]string{"remote", "add"}, args...))
	return captureStdout(t, rootCmd.Execute)
}

func gitRemoteGetURL(t *testing.T, dir, name string) string {
	t.Helper()
	cmd := exec.Command("git", "remote", "get-url", name)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git remote get-url %s: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}

func TestRemoteAddProtocolAndOutputs(t *testing.T) {
	const (
		httpsURL = "https://codeberg.org/owner/repo.git"
		sshURL   = "git@codeberg.org:owner/repo.git"
	)
	tests := []struct {
		name    string
		cfg     string
		repo    *forges.Repository
		format  string
		wantURL string
	}{
		{
			name:    "default https",
			repo:    &forges.Repository{CloneURL: httpsURL, SSHURL: sshURL},
			wantURL: httpsURL,
		},
		{
			name:    "default ssh preference",
			cfg:     "[default]\ngit_protocol = ssh\n",
			repo:    &forges.Repository{CloneURL: httpsURL, SSHURL: sshURL},
			format:  "plain",
			wantURL: sshURL,
		},
		{
			name:    "domain ssh overrides default https",
			cfg:     "[default]\ngit_protocol = https\n\n[codeberg.org]\ngit_protocol = ssh\n",
			repo:    &forges.Repository{CloneURL: httpsURL, SSHURL: sshURL},
			format:  "json",
			wantURL: sshURL,
		},
		{
			name:    "ssh falls back to https when empty",
			cfg:     "[default]\ngit_protocol = ssh\n",
			repo:    &forges.Repository{CloneURL: httpsURL},
			wantURL: httpsURL,
		},
		{
			name:    "html url fallback",
			repo:    &forges.Repository{HTMLURL: "https://codeberg.org/owner/repo"},
			wantURL: httpsURL,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupTestRepo(t, "https://github.com/owner/repo.git")
			t.Chdir(dir)
			resolve.SetTestForge(&mockForge{repoService: &stubRepoGetter{repo: tt.repo}}, "owner", "repo", "codeberg.org")
			t.Cleanup(resolve.ResetTestForge)

			args := []string{"codeberg", "codeberg.org/owner/repo"}
			if tt.format != "" {
				args = append(args, "--output", tt.format)
			}
			out, err := runRemoteAdd(t, tt.cfg, args...)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := gitRemoteGetURL(t, dir, "codeberg"); got != tt.wantURL {
				t.Errorf("remote url = %q, want %q", got, tt.wantURL)
			}
			switch tt.format {
			case "json":
				var got remoteAddResult
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatalf("invalid json %q: %v", out, err)
				}
				if got != (remoteAddResult{Remote: "codeberg", URL: tt.wantURL, Added: true}) {
					t.Errorf("json = %+v", got)
				}
			case "plain":
				if want := "codeberg\t" + tt.wantURL + "\n"; out != want {
					t.Errorf("plain = %q, want %q", out, want)
				}
			default:
				if !strings.Contains(out, "Added remote codeberg -> "+tt.wantURL) {
					t.Errorf("unexpected output: %q", out)
				}
			}
		})
	}
}

func TestRemoteAddExisting(t *testing.T) {
	t.Run("same repo different protocol is left alone", func(t *testing.T) {
		dir := setupTestRepo(t, "https://github.com/owner/repo.git")
		mustGit(t, dir, "remote", "add", "codeberg", "git@codeberg.org:Owner/Repo.git")
		t.Chdir(dir)
		resolve.SetTestForge(&mockForge{repoService: &stubRepoGetter{
			repo: &forges.Repository{CloneURL: "https://codeberg.org/owner/repo.git"},
		}}, "owner", "repo", "codeberg.org")
		t.Cleanup(resolve.ResetTestForge)

		out, err := runRemoteAdd(t, "", "codeberg", "codeberg.org/owner/repo", "--output", "json")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var got remoteAddResult
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("invalid json %q: %v", out, err)
		}
		if got.Added || got.URL != "git@codeberg.org:Owner/Repo.git" {
			t.Errorf("got %+v, want existing url with added=false", got)
		}
		if gotURL := gitRemoteGetURL(t, dir, "codeberg"); gotURL != "git@codeberg.org:Owner/Repo.git" {
			t.Errorf("existing remote changed to %q", gotURL)
		}
	})

	t.Run("different repo reports conflict and leaves remote alone", func(t *testing.T) {
		const existing = "https://gitlab.com/other/project.git"
		dir := setupTestRepo(t, "https://github.com/owner/repo.git")
		mustGit(t, dir, "remote", "add", "codeberg", existing)
		t.Chdir(dir)
		resolve.SetTestForge(&mockForge{repoService: &stubRepoGetter{
			repo: &forges.Repository{CloneURL: "https://codeberg.org/owner/repo.git"},
		}}, "owner", "repo", "codeberg.org")
		t.Cleanup(resolve.ResetTestForge)

		_, err := runRemoteAdd(t, "", "codeberg", "codeberg.org/owner/repo")
		if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), existing) {
			t.Fatalf("err = %v, want conflict mentioning %s", err, existing)
		}
		if gotURL := gitRemoteGetURL(t, dir, "codeberg"); gotURL != existing {
			t.Errorf("existing remote changed to %q, want %q", gotURL, existing)
		}
	})

	t.Run("adds requested name even if another remote matches", func(t *testing.T) {
		dir := setupTestRepo(t, "https://codeberg.org/owner/repo.git")
		t.Chdir(dir)
		resolve.SetTestForge(&mockForge{repoService: &stubRepoGetter{
			repo: &forges.Repository{CloneURL: "https://codeberg.org/owner/repo.git"},
		}}, "owner", "repo", "codeberg.org")
		t.Cleanup(resolve.ResetTestForge)

		if _, err := runRemoteAdd(t, "", "mirror", "codeberg.org/owner/repo"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotURL := gitRemoteGetURL(t, dir, "mirror"); gotURL != "https://codeberg.org/owner/repo.git" {
			t.Errorf("mirror url = %q", gotURL)
		}
	})
}

func TestRemoteAddErrors(t *testing.T) {
	t.Run("arg validation", func(t *testing.T) {
		for _, args := range [][]string{{}, {"only-name"}, {"a", "b", "c"}, {"   ", "owner/repo"}} {
			if _, err := runRemoteAdd(t, "", args...); err == nil {
				t.Errorf("args %v: expected error, got nil", args)
			}
		}
	})

	t.Run("outside git repo", func(t *testing.T) {
		tmp := t.TempDir()
		t.Chdir(tmp)
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(tmp))
		if _, err := runRemoteAdd(t, "", "codeberg", "codeberg.org/owner/repo"); err == nil {
			t.Fatal("expected error outside git repo")
		}
	})

	t.Run("missing clone urls", func(t *testing.T) {
		dir := setupTestRepo(t, "https://github.com/owner/repo.git")
		t.Chdir(dir)
		resolve.SetTestForge(&mockForge{repoService: &stubRepoGetter{repo: &forges.Repository{}}}, "owner", "repo", "codeberg.org")
		t.Cleanup(resolve.ResetTestForge)
		if _, err := runRemoteAdd(t, "", "codeberg", "codeberg.org/owner/repo"); err == nil || !strings.Contains(err.Error(), "no clone URL") {
			t.Fatalf("err = %v, want no clone URL error", err)
		}
	})
}

func TestRemoteAddResolvesHostArg(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/owner/repo" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"full_name": "owner/repo",
			"name":      "repo",
			"owner":     map[string]any{"login": "owner"},
			"clone_url": srvURL + "/owner/repo.git",
			"ssh_url":   "git@mirror.test:owner/repo.git",
		})
	}))
	defer srv.Close()
	srvURL = srv.URL

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	dir := setupTestRepo(t, "https://github.com/owner/repo.git")
	t.Chdir(dir)
	resolve.ResetTestForge()
	cfg := "[" + u.Host + "]\ntype = gitea\nscheme = http\ngit_protocol = ssh\n"
	if _, err := runRemoteAdd(t, cfg, "mirror", u.Host+"/owner/repo"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := gitRemoteGetURL(t, dir, "mirror"); got != "git@mirror.test:owner/repo.git" {
		t.Errorf("mirror url = %q, want ssh url", got)
	}
}
