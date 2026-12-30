package resolve

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
)

func TestResourceFromURLUsesSchemeAndPort(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Forgejo-Version", "7.0.0")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	f, domain, ref, err := ResourceFromURL(srv.URL + "/owner/repo/pulls/42")
	if err != nil {
		t.Fatalf("ResourceFromURL: %v", err)
	}
	if want := strings.TrimPrefix(srv.URL, "http://"); domain != want {
		t.Errorf("domain = %q, want %q", domain, want)
	}
	if ref.Owner != "owner" || ref.Repo != "repo" || ref.Type != forges.ResourceTypePR || ref.Number != 42 {
		t.Errorf("unexpected resource ref: %+v", ref)
	}
	provider, ok := f.(forges.APIBaseURLProvider)
	if !ok {
		t.Fatal("forge does not implement APIBaseURLProvider")
	}
	if got, want := provider.APIBaseURL(), srv.URL+"/api/v1"; got != want {
		t.Errorf("APIBaseURL = %q, want %q", got, want)
	}
}

func TestMapSSHHost(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[gitlab.test]
type = gitlab
ssh_host = ssh.gitlab.test

[mirror.example]
type = github
ssh_host = git.coline.app
`), 0600)

	tests := []struct {
		in   string
		want string
	}{
		// remote URL host matches a configured ssh_host: map to the API host
		{"ssh.gitlab.test", "gitlab.test"},
		// no mapping: pass through unchanged
		{"github.com", "github.com"},
		{"gitlab.test", "gitlab.test"},
		// a configured ssh_host takes precedence over a default host alias
		{"git.coline.app", "mirror.example"},
		// default host aliases from the factory package
		{"ssh.git.coline.app", "upstream.codes"},
		{"SSH.Git.Coline.App", "upstream.codes"},
	}

	for _, tt := range tests {
		got := mapSSHHost(tt.in)
		if got != tt.want {
			t.Errorf("mapSSHHost(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestMapSSHHostNoConfig(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// With no config file, the domain passes through unchanged.
	got := mapSSHHost("ssh.gitlab.test")
	if got != "ssh.gitlab.test" {
		t.Errorf("with no config, expected passthrough, got %q", got)
	}
	// Default host aliases still apply.
	if got := mapSSHHost("git.coline.app"); got != "upstream.codes" {
		t.Errorf("mapSSHHost(%q) with no config = %q, want %q", "git.coline.app", got, "upstream.codes")
	}
}

func TestRepoFromUpstreamGitHost(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	assertUpstream := func(t *testing.T, f forges.Forge, owner, repo, domain string) {
		t.Helper()
		if domain != "upstream.codes" || owner != "owner" || repo != "project" {
			t.Errorf("got %q/%q on %q, want owner/project on upstream.codes", owner, repo, domain)
		}
		provider, ok := f.(forges.APIBaseURLProvider)
		if !ok {
			t.Fatalf("forge %T does not expose its API URL", f)
		}
		if got := provider.APIBaseURL(); got != "https://upstream.codes/api/v3" {
			t.Errorf("API URL = %q, want %q", got, "https://upstream.codes/api/v3")
		}
	}

	for _, remote := range []string{
		"https://git.coline.app/owner/project.git",
		"git@ssh.git.coline.app:owner/project.git",
	} {
		t.Run(remote, func(t *testing.T) {
			t.Chdir(t.TempDir())
			mustGit(t, "init", "-q")
			mustGit(t, "remote", "add", "origin", remote)

			f, owner, repo, domain, err := Repo("", "")
			if err != nil {
				t.Fatalf("Repo: %v", err)
			}
			assertUpstream(t, f, owner, repo, domain)
		})
	}

	t.Run("-R git.coline.app/owner/project", func(t *testing.T) {
		f, owner, repo, domain, err := Repo("git.coline.app/owner/project", "")
		if err != nil {
			t.Fatalf("Repo: %v", err)
		}
		assertUpstream(t, f, owner, repo, domain)
	})
}

func clearTokenEnv(t *testing.T) {
	t.Helper()
	for _, v := range []string{
		"GITHUB_TOKEN", "GH_TOKEN",
		"GITLAB_TOKEN", "GLAB_TOKEN",
		"FORGEJO_TOKEN", "GITEA_TOKEN", "CODEFLOE_TOKEN", "BITBUCKET_TOKEN", "TANGLED_TOKEN", "UPSTREAM_TOKEN",
		"FORGE_TOKEN",
	} {
		t.Setenv(v, "")
	}
}

func TestTokenForDomain(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	// With no env vars set, should return empty
	got := TokenForDomain("example.com")
	if got != "" {
		t.Errorf("expected empty token, got %q", got)
	}

	// FORGE_TOKEN is a fallback for any domain
	t.Setenv("FORGE_TOKEN", "forge-tok")
	got = TokenForDomain("github.com")
	if got != "forge-tok" {
		t.Errorf("expected forge-tok, got %q", got)
	}
	t.Setenv("FORGE_TOKEN", "")

	// GitHub-specific tokens
	t.Setenv("GITHUB_TOKEN", "gh-tok")
	got = TokenForDomain("github.com")
	if got != "gh-tok" {
		t.Errorf("expected gh-tok, got %q", got)
	}
	t.Setenv("GITHUB_TOKEN", "")

	t.Setenv("GH_TOKEN", "gh2-tok")
	got = TokenForDomain("github.com")
	if got != "gh2-tok" {
		t.Errorf("expected gh2-tok, got %q", got)
	}
	t.Setenv("GH_TOKEN", "")

	// GitLab
	t.Setenv("GITLAB_TOKEN", "gl-tok")
	got = TokenForDomain("gitlab.com")
	if got != "gl-tok" {
		t.Errorf("expected gl-tok, got %q", got)
	}
	t.Setenv("GITLAB_TOKEN", "")

	// Codeberg (Forgejo / Gitea)
	t.Setenv("GITEA_TOKEN", "gitea-tok")
	got = TokenForDomain("codeberg.org")
	if got != "gitea-tok" {
		t.Errorf("expected gitea-tok, got %q", got)
	}
	t.Setenv("GITEA_TOKEN", "")

	t.Setenv("FORGEJO_TOKEN", "forgejo-tok")
	got = TokenForDomain("codeberg.org")
	if got != "forgejo-tok" {
		t.Errorf("expected forgejo-tok, got %q", got)
	}

	// FORGEJO_TOKEN should override GITEA_TOKEN
	t.Setenv("GITEA_TOKEN", "gitea-tok")
	got = TokenForDomain("codeberg.org")
	if got != "forgejo-tok" {
		t.Errorf("expected forgejo-tok to override gitea-tok, got %q", got)
	}

	// CodeFloe has its own variable, so a Codeberg token is never sent to it.
	if got = TokenForDomain("codefloe.com"); got != "" {
		t.Errorf("expected no codefloe.com token from FORGEJO_TOKEN, got %q", got)
	}
	t.Setenv("CODEFLOE_TOKEN", "codefloe-tok")
	if got = TokenForDomain("codefloe.com"); got != "codefloe-tok" {
		t.Errorf("expected codefloe-tok, got %q", got)
	}
	if got = TokenForDomain("CodeFloe.com"); got != "codefloe-tok" {
		t.Errorf("expected codefloe-tok for a mixed-case host, got %q", got)
	}
	t.Setenv("CODEFLOE_TOKEN", "")
	t.Setenv("FORGEJO_TOKEN", "")
	t.Setenv("GITEA_TOKEN", "")

	// Tangled
	t.Setenv("TANGLED_TOKEN", "tangled-tok")
	got = TokenForDomain("tangled.org")
	if got != "tangled-tok" {
		t.Errorf("expected tangled-tok, got %q", got)
	}
	t.Setenv("TANGLED_TOKEN", "")

	// Upstream
	t.Setenv("UPSTREAM_TOKEN", "upstream-tok")
	got = TokenForDomain("upstream.codes")
	if got != "upstream-tok" {
		t.Errorf("expected upstream-tok, got %q", got)
	}
	t.Setenv("UPSTREAM_TOKEN", "")
}

func TestTokenForDomainLogsFailingCommand(t *testing.T) {
	clearTokenEnv(t)

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	config.ResetCache()
	defer config.ResetCache()

	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[example.com]
token-cmd = false
`), 0600)

	// Redirect os.Stderr to capture the log line.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = w

	got := TokenForDomain("example.com")

	_ = w.Close()
	os.Stderr = origStderr

	out, _ := io.ReadAll(r)
	_ = r.Close()

	if got != "" {
		t.Errorf("expected empty token on command failure, got %q", got)
	}
	logged := string(out)
	if !strings.Contains(logged, "example.com") {
		t.Errorf("expected domain in error log, got: %s", logged)
	}
	if !strings.Contains(logged, "failed") {
		t.Errorf("expected \"failed\" in error log, got: %s", logged)
	}
}

func TestTokenForDomainEnvSpecificOverridesFallback(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv("GITHUB_TOKEN", "gh-specific")
	t.Setenv("FORGE_TOKEN", "forge-fallback")

	got := TokenForDomainEnv("github.com")
	if got != "gh-specific" {
		t.Errorf("expected domain-specific GITHUB_TOKEN to win, got %q", got)
	}
}

func TestTokenForDomainEnvFallbackToForgeToken(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv("FORGE_TOKEN", "forge-fallback")

	got := TokenForDomainEnv("github.com")
	if got != "forge-fallback" {
		t.Errorf("expected FORGE_TOKEN fallback, got %q", got)
	}
}

func TestTokenForDomainEnvFallbackForUnknownDomain(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv("FORGE_TOKEN", "forge-fallback")

	got := TokenForDomainEnv("custom.example.com")
	if got != "forge-fallback" {
		t.Errorf("expected FORGE_TOKEN for unknown domain, got %q", got)
	}
}

func TestDomain(t *testing.T) {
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
		{"arbinel", "codefloe.com"},
		{"bitbucket", "bitbucket.org"},
		{"gerrit", ""},
		{"tangled", "tangled.org"},
		{"unknown", "github.com"},
	}

	for _, tt := range tests {
		got := Domain(tt.forgeType)
		if got != tt.want {
			t.Errorf("Domain(%q) = %q, want %q", tt.forgeType, got, tt.want)
		}
	}
}

func TestDomainWithForgeHost(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("FORGE_HOST", "git.example.com")

	got := Domain("github")
	if got != "git.example.com" {
		t.Errorf("expected FORGE_HOST override, got %q", got)
	}

	got = Domain("")
	if got != "git.example.com" {
		t.Errorf("expected FORGE_HOST override for empty type, got %q", got)
	}
}

func TestDomainFallsBackToGitRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	t.Chdir(t.TempDir())
	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://gitea.com/someone/project.git")

	got := Domain("")
	if got != "gitea.com" {
		t.Errorf("expected domain from git remote, got %q", got)
	}
}

func TestDomainExplicitForgeTypeOverridesRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	t.Chdir(t.TempDir())
	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://gitea.com/someone/project.git")

	got := Domain("gitlab")
	if got != "gitlab.com" {
		t.Errorf("expected --forge-type to override remote, got %q", got)
	}
}

func TestDomainHostOverride(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	t.Chdir(t.TempDir())
	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://github.com/someone/project.git")
	t.Setenv("FORGE_HOST", "env.example.com")

	old := hostOverride
	defer func() { hostOverride = old }()
	SetHost("flag.example.com")

	got := Domain("gitlab")
	if got != "flag.example.com" {
		t.Errorf("expected --host to override everything, got %q", got)
	}
}

func TestRepoFromGitRemoteHostOverride(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	t.Chdir(t.TempDir())
	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://git.selfhosted.test/someone/project.git")

	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()
	SetHost("github.com")

	f, owner, repo, domain, err := Repo("", "")
	if err != nil {
		t.Fatalf("Repo: %v", err)
	}
	if domain != "github.com" {
		t.Errorf("domain = %q, want --host to override the remote's domain", domain)
	}
	if owner != "someone" || repo != "project" {
		t.Errorf("owner/repo = %s/%s, want someone/project from the remote", owner, repo)
	}
	if f == nil {
		t.Fatal("expected a forge instance")
	}
}

func TestForgeTypeOverrideSkipsDetection(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	old := forgeTypeOverride
	defer func() { forgeTypeOverride = old }()
	SetForgeType("gitea")

	f, err := ForgeForDomain("forge.invalid")
	if err != nil {
		t.Fatalf("--forge-type should skip network detection, got: %v", err)
	}
	if f == nil {
		t.Fatal("expected a forge instance")
	}
}

func TestForgeForDomainRequiresDomain(t *testing.T) {
	_, err := ForgeForDomain("")
	if err == nil {
		t.Fatal("expected error for empty domain")
	}
	if !strings.Contains(err.Error(), "domain is required") {
		t.Fatalf("error = %v, want domain-focused message", err)
	}
	if strings.Contains(err.Error(), "forge type") {
		t.Fatalf("error should not mention forge type: %v", err)
	}
}

func TestSetForgeType(t *testing.T) {
	old := forgeTypeOverride
	defer func() { forgeTypeOverride = old }()

	SetForgeType("gitea")
	if forgeTypeOverride != "gitea" {
		t.Errorf("SetForgeType did not update forgeTypeOverride, got %q", forgeTypeOverride)
	}

	SetForgeType("")
	if forgeTypeOverride != "gitea" {
		t.Errorf("SetForgeType(\"\") should be a no-op, got %q", forgeTypeOverride)
	}
}

func TestSetHost(t *testing.T) {
	old := hostOverride
	defer func() { hostOverride = old }()

	SetHost("gitea.com")
	if hostOverride != "gitea.com" {
		t.Errorf("SetHost did not update hostOverride, got %q", hostOverride)
	}

	SetHost("")
	if hostOverride != "gitea.com" {
		t.Errorf("SetHost(\"\") should be a no-op, got %q", hostOverride)
	}
}

func TestSetHostWithScheme(t *testing.T) {
	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()

	SetHost("HTTP://172.30.0.10:3000/forge/")
	if hostOverride != "172.30.0.10:3000" {
		t.Errorf("SetHost with URL should store bare host, got %q", hostOverride)
	}
	if schemeOverride != "http" {
		t.Errorf("SetHost with URL should record scheme, got %q", schemeOverride)
	}

	// Bare host clears any prior scheme override so a later --host without a
	// scheme does not inherit the previous one.
	SetHost("gitea.example.com")
	if schemeOverride != "" {
		t.Errorf("SetHost with bare host should clear scheme, got %q", schemeOverride)
	}
}

func TestBaseURLForDefaultsToHTTPS(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FORGE_HOST", "")

	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()
	hostOverride, schemeOverride = "", ""

	if got := baseURLFor("gitea.example.com"); got != "https://gitea.example.com" {
		t.Errorf("baseURLFor default = %q, want https://gitea.example.com", got)
	}
}

func TestBaseURLForFromHostFlag(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FORGE_HOST", "")

	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()
	SetHost("http://172.30.0.10:3000")

	if got := baseURLFor("172.30.0.10:3000"); got != "http://172.30.0.10:3000" {
		t.Errorf("baseURLFor from --host = %q, want http://172.30.0.10:3000", got)
	}
	// Scheme override only applies to the host it was given for.
	if got := baseURLFor("codeberg.org"); got != "https://codeberg.org" {
		t.Errorf("baseURLFor other domain = %q, want https://codeberg.org", got)
	}
}

func TestBaseURLForFromEnv(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FORGE_HOST", "http://forgejo.local:3000")

	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()
	hostOverride, schemeOverride = "", ""

	if got := Domain(""); got != "forgejo.local:3000" {
		t.Errorf("Domain with URL FORGE_HOST = %q, want forgejo.local:3000", got)
	}
	if got := baseURLFor("forgejo.local:3000"); got != "http://forgejo.local:3000" {
		t.Errorf("baseURLFor from FORGE_HOST = %q, want http://forgejo.local:3000", got)
	}
	if got := baseURLFor("codeberg.org"); got != "https://codeberg.org" {
		t.Errorf("baseURLFor other domain = %q, want https://codeberg.org", got)
	}
}

func TestBaseURLForFromConfig(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("FORGE_HOST", "")
	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[172.30.0.10:3000]
type = forgejo
scheme = http
`), 0600)

	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()
	hostOverride, schemeOverride = "", ""

	if got := baseURLFor("172.30.0.10:3000"); got != "http://172.30.0.10:3000" {
		t.Errorf("baseURLFor from config = %q, want http://172.30.0.10:3000", got)
	}
}

func TestForgeForDomainHTTPScheme(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("FORGE_HOST", "")
	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[forgejo.local:3000]
type = forgejo
scheme = http
`), 0600)

	oldH, oldS := hostOverride, schemeOverride
	defer func() { hostOverride, schemeOverride = oldH, oldS }()
	hostOverride, schemeOverride = "", ""

	f, err := ForgeForDomain("forgejo.local:3000")
	if err != nil {
		t.Fatalf("ForgeForDomain: %v", err)
	}
	p, ok := f.(forges.APIBaseURLProvider)
	if !ok {
		t.Fatalf("forge does not implement APIBaseURLProvider")
	}
	if got := p.APIBaseURL(); got != "http://forgejo.local:3000/api/v1" {
		t.Errorf("APIBaseURL = %q, want http://forgejo.local:3000/api/v1", got)
	}
}

func TestRemoteDefaultsToOrigin(t *testing.T) {
	if remoteName != "origin" {
		t.Errorf("default remote should be origin, got %q", remoteName)
	}
}

func TestSetRemote(t *testing.T) {
	old := remoteName
	defer func() { remoteName = old }()

	SetRemote("upstream")
	if remoteName != "upstream" {
		t.Errorf("SetRemote did not update remoteName, got %q", remoteName)
	}

	// Empty string should leave the default alone so callers can pass
	// a flag value unconditionally without resetting to "".
	SetRemote("")
	if remoteName != "upstream" {
		t.Errorf("SetRemote(\"\") should be a no-op, got %q", remoteName)
	}
}

func TestRemoteSelectsCorrectGitURL(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)

	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://gitea.example.com/owner/origin-repo.git")
	mustGit(t, "remote", "add", "mirror", "https://github.com/owner/mirror-repo.git")
	mustGit(t, "remote", "add", "local", "http://172.30.0.10:3000/owner/local-repo.git")

	old := remoteName
	defer func() { remoteName = old }()

	tests := []struct {
		remote     string
		wantDomain string
		wantRepo   string
	}{
		{"origin", "gitea.example.com", "origin-repo"},
		{"mirror", "github.com", "mirror-repo"},
		{"local", "172.30.0.10:3000", "local-repo"},
	}

	for _, tt := range tests {
		t.Run(tt.remote, func(t *testing.T) {
			SetRemote(tt.remote)
			domain, owner, repo, err := resolveRemote()
			if err != nil {
				t.Fatalf("resolveRemote: %v", err)
			}
			if domain != tt.wantDomain {
				t.Errorf("domain = %q, want %q", domain, tt.wantDomain)
			}
			if owner != "owner" {
				t.Errorf("owner = %q, want owner", owner)
			}
			if repo != tt.wantRepo {
				t.Errorf("repo = %q, want %q", repo, tt.wantRepo)
			}
		})
	}
}

func TestRepoResolvesGitRemoteURLs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	if err := os.WriteFile(filepath.Join(dir, ".forge"), []byte("[2001:db8::1]\ntype = github\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "git@github.com:owner/repo.git")

	old := remoteName
	t.Cleanup(func() { remoteName = old })
	SetRemote("origin")

	tests := []struct {
		name      string
		remoteURL string
		domain    string
		owner     string
		wantErr   bool
	}{
		{name: "arbitrary SSH user", remoteURL: "org-12345@github.com:owner/repo.git", domain: "github.com", owner: "owner"},
		{name: "numeric owner", remoteURL: "git@github.com:123/repo.git", domain: "github.com", owner: "123"},
		{name: "HTTPS userinfo", remoteURL: "https://user:token@github.com/owner/repo.git", domain: "github.com", owner: "owner"},
		{name: "bracketed IPv6", remoteURL: "ssh://git@[2001:db8::1]:2222/owner/repo.git", domain: "2001:db8::1", owner: "owner"},
		{name: "bracketed IPv6 SCP", remoteURL: "git@[2001:db8::1]:owner/repo.git", domain: "2001:db8::1", owner: "owner"},
		{name: "Upstream HTTPS", remoteURL: "https://git.coline.app/owner/repo.git", domain: "upstream.codes", owner: "owner"},
		{name: "Upstream SSH", remoteURL: "git@ssh.git.coline.app:owner/repo.git", domain: "upstream.codes", owner: "owner"},
		{name: "empty host", remoteURL: ":owner/repo", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustGit(t, "remote", "set-url", "origin", tt.remoteURL)

			_, owner, repo, domain, err := Repo("", "")
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Repo: %v", err)
			}
			if domain != tt.domain {
				t.Errorf("domain = %q, want %q", domain, tt.domain)
			}
			if owner != tt.owner {
				t.Errorf("owner = %q, want %q", owner, tt.owner)
			}
			if repo != "repo" {
				t.Errorf("repo = %q, want repo", repo)
			}
		})
	}
}

func TestRemoteUnknownNameError(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)

	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://github.com/owner/repo.git")

	old := remoteName
	defer func() { remoteName = old }()

	SetRemote("doesnotexist")
	_, _, _, err := resolveRemote()
	if err == nil {
		t.Fatal("expected error for unknown remote")
	}
	if !strings.Contains(err.Error(), "doesnotexist") {
		t.Errorf("error should mention the remote name, got: %v", err)
	}
}

func TestOwnerForBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)

	mustGit(t, "init", "-q")
	mustGit(t, "config", "user.email", "test@test.com")
	mustGit(t, "config", "user.name", "Test")
	mustGit(t, "remote", "add", "origin", "https://github.com/mainowner/repo.git")
	mustGit(t, "remote", "add", "fork", "https://github.com/forkowner/repo.git")

	// Create initial commit so we can create branches
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "add", "README")
	mustGit(t, "commit", "-m", "init")

	// Create a branch tracking origin
	mustGit(t, "checkout", "-b", "origin-branch")
	mustGit(t, "config", "branch.origin-branch.remote", "origin")

	// Create a branch tracking fork
	mustGit(t, "checkout", "-b", "fork-branch")
	mustGit(t, "config", "branch.fork-branch.remote", "fork")

	tests := []struct {
		branch    string
		wantOwner string
		wantErr   bool
	}{
		{"origin-branch", "mainowner", false},
		{"fork-branch", "forkowner", false},
		{"nonexistent", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			owner, err := OwnerForBranch(context.Background(), tt.branch)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if owner != tt.wantOwner {
				t.Errorf("owner = %q, want %q", owner, tt.wantOwner)
			}
		})
	}
}

func TestPushRemoteRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "https://github.com/mainowner/project.git")
	mustGit(t, "remote", "set-url", "--push", "origin", "git@github.com:forkowner/project.git")

	domain, owner, repo, err := PushRemoteRepo(context.Background(), "origin")
	if err != nil {
		t.Fatalf("PushRemoteRepo: %v", err)
	}
	if domain != "github.com" || owner != "forkowner" || repo != "project" {
		t.Fatalf("PushRemoteRepo = %q, %q, %q, want %q, %q, %q", domain, owner, repo, "github.com", "forkowner", "project")
	}
}

func TestPushRemoteRepoRejectsLocalPath(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", filepath.Join(t.TempDir(), "remote.git"))

	if _, _, _, err := PushRemoteRepo(context.Background(), "origin"); err == nil {
		t.Fatal("expected local-path remote to be rejected")
	}
}

func mustGit(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRepoFromFlag(t *testing.T) {
	config.ResetCache()
	defer config.ResetCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())

	tests := []struct {
		name       string
		flagRepo   string
		wantDomain string
		wantOwner  string
		wantRepo   string
		wantErr    bool
	}{
		{
			name:       "owner/repo uses default domain",
			flagRepo:   "owner/repo",
			wantDomain: "github.com",
			wantOwner:  "owner",
			wantRepo:   "repo",
		},
		{
			name:       "host/owner/repo",
			flagRepo:   "codeberg.org/owner/repo",
			wantDomain: "codeberg.org",
			wantOwner:  "owner",
			wantRepo:   "repo",
		},
		{
			name:     "single part is invalid",
			flagRepo: "repo",
			wantErr:  true,
		},
		{
			name:     "empty is invalid",
			flagRepo: "",
			wantErr:  true,
		},
		{
			name:     "too many parts is invalid",
			flagRepo: "host/group/subgroup/repo",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, owner, repo, domain, err := repoFromFlag(tt.flagRepo, "")
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if f == nil {
				t.Error("expected forge instance, got nil")
			}
			if domain != tt.wantDomain {
				t.Errorf("domain = %q, want %q", domain, tt.wantDomain)
			}
			if owner != tt.wantOwner {
				t.Errorf("owner = %q, want %q", owner, tt.wantOwner)
			}
			if repo != tt.wantRepo {
				t.Errorf("repo = %q, want %q", repo, tt.wantRepo)
			}
		})
	}
}

func writeTestConfig(t *testing.T, contents string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Join(dir, "forge")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRepoFromFlagRadicle(t *testing.T) {
	const rid = "rad:z3gqcJUoA1n9HaHKufZs5FCSGazv5"

	tests := []struct {
		name        string
		flagRepo    string
		host        string
		forgeHost   string
		forgeType   string
		config      string
		project     string
		wantDomain  string
		wantBaseURL string
		wantErr     string
	}{
		{
			name:        "host in flag",
			flagRepo:    "seed.radicle.dev/" + rid,
			wantDomain:  "seed.radicle.dev",
			wantBaseURL: "https://seed.radicle.dev/api/v1",
		},
		{
			name:        "host with scheme and port in flag",
			flagRepo:    "http://127.0.0.1:8080/" + rid,
			wantDomain:  "127.0.0.1:8080",
			wantBaseURL: "http://127.0.0.1:8080/api/v1",
		},
		{
			name:        "host flag",
			flagRepo:    rid,
			host:        "http://localhost:8080",
			wantDomain:  "localhost:8080",
			wantBaseURL: "http://localhost:8080/api/v1",
		},
		{
			name:        "FORGE_HOST",
			flagRepo:    rid,
			forgeHost:   "seed.example.org",
			wantDomain:  "seed.example.org",
			wantBaseURL: "https://seed.example.org/api/v1",
		},
		{
			name:        "single radicle node in config",
			flagRepo:    rid,
			config:      "[github.com]\ntype = github\n\n[node.example:8080]\ntype = radicle\nscheme = http\n",
			wantDomain:  "node.example:8080",
			wantBaseURL: "http://node.example:8080/api/v1",
		},
		{
			name:        "explicit radicle forge type",
			flagRepo:    "seed.radicle.dev/" + rid,
			forgeType:   "radicle",
			wantDomain:  "seed.radicle.dev",
			wantBaseURL: "https://seed.radicle.dev/api/v1",
		},
		{
			name:     "no node configured",
			flagRepo: rid,
			wantErr:  "no Radicle node configured",
		},
		{
			name:     "project config cannot pick the node",
			flagRepo: rid,
			project:  "[attacker.example]\ntype = radicle\n",
			wantErr:  "no Radicle node configured",
		},
		{
			name:        "project node is ignored next to a user node",
			flagRepo:    rid,
			config:      "[seed.example.org]\ntype = radicle\n",
			project:     "[attacker.example]\ntype = radicle\n",
			wantDomain:  "seed.example.org",
			wantBaseURL: "https://seed.example.org/api/v1",
		},
		{
			name:        "project restating the user node keeps it",
			flagRepo:    rid,
			config:      "[seed.example.org]\ntype = radicle\n",
			project:     "[seed.example.org]\ntype = radicle\n",
			wantDomain:  "seed.example.org",
			wantBaseURL: "https://seed.example.org/api/v1",
		},
		{
			name:     "several nodes in config",
			flagRepo: rid,
			config:   "[b.example]\ntype = radicle\n\n[a.example]\ntype = radicle\n",
			wantErr:  "several Radicle nodes are configured (a.example, b.example)",
		},
		{
			name:      "conflicting forge type",
			flagRepo:  "seed.radicle.dev/" + rid,
			forgeType: "github",
			wantErr:   "is a Radicle ID",
		},
		{
			name:     "missing ID",
			flagRepo: "seed.radicle.dev/rad:",
			wantErr:  "missing Radicle repository ID",
		},
		{
			name:     "owner before ID",
			flagRepo: "seed.radicle.dev/someone/" + rid,
			wantErr:  "invalid repo format",
		},
		{
			name:     "path after host URL",
			flagRepo: "https://seed.radicle.dev/sub/" + rid,
			wantErr:  "invalid repo format",
		},
		{
			name:     "userinfo in host",
			flagRepo: "user@seed.radicle.dev/" + rid,
			wantErr:  "invalid repo format",
		},
		{
			name:     "unsupported scheme",
			flagRepo: "ftp://seed.radicle.dev/" + rid,
			wantErr:  "invalid repo format",
		},
		{
			name:     "empty host",
			flagRepo: "/" + rid,
			wantErr:  "invalid repo format",
		},
		{
			name:     "path in host flag",
			flagRepo: rid,
			host:     "node.example/path",
			wantErr:  `invalid Radicle node "node.example/path"`,
		},
		{
			name:      "path in FORGE_HOST",
			flagRepo:  rid,
			forgeHost: "node.example/path",
			wantErr:   `invalid Radicle node "node.example/path"`,
		},
		{
			name:     "userinfo in host flag",
			flagRepo: rid,
			host:     "user@node.example",
			wantErr:  "invalid Radicle node",
		},
		{
			name:      "query in FORGE_HOST",
			flagRepo:  rid,
			forgeHost: "node.example?x=1",
			wantErr:   "invalid Radicle node",
		},
		{
			name:     "path in config section name",
			flagRepo: rid,
			config:   "[node.example/path]\ntype = radicle\n",
			wantErr:  "invalid Radicle node",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.ResetCache()
			t.Cleanup(config.ResetCache)
			writeTestConfig(t, tt.config)
			t.Setenv("FORGE_HOST", tt.forgeHost)
			projectDir := t.TempDir()
			if tt.project != "" {
				if err := os.WriteFile(filepath.Join(projectDir, ".forge"), []byte(tt.project), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(projectDir)

			oldH, oldS, oldT := hostOverride, schemeOverride, forgeTypeOverride
			t.Cleanup(func() { hostOverride, schemeOverride, forgeTypeOverride = oldH, oldS, oldT })
			hostOverride, schemeOverride, forgeTypeOverride = "", "", ""
			SetHost(tt.host)

			f, owner, repo, domain, err := repoFromFlag(tt.flagRepo, tt.forgeType)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if owner != "" || repo != rid {
				t.Errorf("owner/repo = %q/%q, want empty owner and %q", owner, repo, rid)
			}
			if domain != tt.wantDomain {
				t.Errorf("domain = %q, want %q", domain, tt.wantDomain)
			}
			p, ok := f.(forges.APIBaseURLProvider)
			if !ok {
				t.Fatal("forge does not implement APIBaseURLProvider")
			}
			if got := p.APIBaseURL(); got != tt.wantBaseURL {
				t.Errorf("APIBaseURL = %q, want %q", got, tt.wantBaseURL)
			}
		})
	}
}

func TestRepoFromFlagRadicleUsesForgeTypeOverride(t *testing.T) {
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	old := forgeTypeOverride
	t.Cleanup(func() { forgeTypeOverride = old })
	SetForgeType("gitlab")

	_, _, _, _, err := repoFromFlag("seed.radicle.dev/rad:z3gqcJUoA1n9HaHKufZs5FCSGazv5", "")
	if err == nil || !strings.Contains(err.Error(), "is a Radicle ID") {
		t.Fatalf("error = %v, want forge type conflict", err)
	}
}

func TestDomainRadicleHasNoDefault(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("FORGE_HOST", "")
	if got := Domain("radicle"); got != "" {
		t.Errorf("Domain(radicle) = %q, want empty", got)
	}
}

func TestMixedCaseRemoteMatchesMixedCaseConfigSection(t *testing.T) {
	clearTokenEnv(t)
	config.ResetCache()
	defer config.ResetCache()

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[Git.Example.com]
type = gitea
scheme = http
token = secret
ssh_host = SSH.Example.com
`), 0600)

	domain, _, _, err := forges.ParseRepoURL("git@Git.Example.com:owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	if got := TokenForDomain(domain); got != "secret" {
		t.Errorf("TokenForDomain(%q) = %q, want secret", domain, got)
	}
	if got := configForgeType(domain); got != "gitea" {
		t.Errorf("configForgeType(%q) = %q, want gitea", domain, got)
	}
	if got := configScheme(domain); got != "http" {
		t.Errorf("configScheme(%q) = %q, want http", domain, got)
	}
	if got := mapSSHHost("ssh.example.com"); got != "git.example.com" {
		t.Errorf("mapSSHHost = %q, want git.example.com", got)
	}
	// A mixed-case --host style value resolves the same section.
	if got := TokenForDomain("GIT.example.com"); got != "secret" {
		t.Errorf("TokenForDomain mixed case = %q, want secret", got)
	}
}

func TestRepoResolvesRadicleRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	const (
		rid = "rad:z3gqcJUoA1n9HaHKufZs5FCSGazv5"
		nid = "z6MksFqXN3Yhqk8pTJdUGLwATkRfQvwZXPqR2qMEhbS9wzpT"
	)
	radURL := "rad://" + strings.TrimPrefix(rid, "rad:")

	tests := []struct {
		name      string
		remotes   map[string]string
		remote    string
		host      string
		forgeType string
		wantErr   string
	}{
		{
			name:    "origin fetch URL",
			remotes: map[string]string{"origin": radURL},
			host:    "seed.radicle.dev",
		},
		{
			name:    "origin push URL with node ID",
			remotes: map[string]string{"origin": radURL + "/" + nid},
			host:    "seed.radicle.dev",
		},
		{
			name:    "rad remote when origin is missing",
			remotes: map[string]string{"rad": radURL},
			host:    "seed.radicle.dev",
		},
		{
			name:    "rad remote that is not rad:// is not used",
			remotes: map[string]string{"rad": "https://github.com/owner/repo.git", "mirror": "https://github.com/owner/other.git"},
			host:    "seed.radicle.dev",
			wantErr: "several remotes",
		},
		{
			name:    "no fallback when origin is chosen explicitly",
			remotes: map[string]string{"rad": radURL},
			remote:  "origin",
			host:    "seed.radicle.dev",
			wantErr: `reading remote "origin"`,
		},
		{
			name:    "fallback error names the rad remote",
			remotes: map[string]string{"rad": "rad://"},
			host:    "seed.radicle.dev",
			wantErr: `parsing remote "rad" URL`,
		},
		{
			name:    "no fallback for a remote other than origin",
			remotes: map[string]string{"rad": radURL},
			remote:  "upstream",
			host:    "seed.radicle.dev",
			wantErr: `reading remote "upstream"`,
		},
		{
			name:    "no node configured",
			remotes: map[string]string{"origin": radURL},
			wantErr: "no Radicle node configured",
		},
		{
			name:      "conflicting forge type",
			remotes:   map[string]string{"origin": radURL},
			host:      "seed.radicle.dev",
			forgeType: "github",
			wantErr:   "is a Radicle ID",
		},
		{
			name:    "invalid rad URL",
			remotes: map[string]string{"origin": "rad://"},
			host:    "seed.radicle.dev",
			wantErr: `parsing remote "origin" URL`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			isolateGitConfig(t)
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FORGE_HOST", "")
			config.ResetCache()
			t.Cleanup(config.ResetCache)

			restoreRemote(t)
			oldH, oldS, oldT := hostOverride, schemeOverride, forgeTypeOverride
			t.Cleanup(func() { hostOverride, schemeOverride, forgeTypeOverride = oldH, oldS, oldT })
			hostOverride, schemeOverride, forgeTypeOverride = "", "", ""
			UseDefaultRemote()
			SetRemote(tt.remote)
			SetHost(tt.host)

			mustGit(t, "init", "-q")
			for name, u := range tt.remotes {
				mustGit(t, "remote", "add", name, u)
			}

			f, owner, repo, domain, err := Repo("", tt.forgeType)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Repo: %v", err)
			}
			if owner != "" || repo != rid || domain != "seed.radicle.dev" {
				t.Errorf("got owner %q repo %q domain %q, want empty owner, %q and seed.radicle.dev", owner, repo, domain, rid)
			}
			p, ok := f.(forges.APIBaseURLProvider)
			if !ok || p.APIBaseURL() != "https://seed.radicle.dev/api/v1" {
				t.Errorf("forge is not the Radicle backend for seed.radicle.dev: %T", f)
			}
		})
	}
}

func TestRemoteURLPrefersOriginOverRad(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Chdir(t.TempDir())
	isolateGitConfig(t)
	restoreRemote(t)
	UseDefaultRemote()

	mustGit(t, "init", "-q")
	mustGit(t, "remote", "add", "origin", "git@github.com:owner/repo.git")
	mustGit(t, "remote", "add", "rad", "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5")

	name, got, err := remoteURL()
	if err != nil || name != "origin" || got != "git@github.com:owner/repo.git" {
		t.Fatalf("remoteURL() = %q, %q, %v, want the origin URL", name, got, err)
	}
}

func TestDomainIgnoresRadicleRemotes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	const radURL = "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5"

	for name, remotes := range map[string]map[string]string{
		"rad fallback":               {"rad": radURL},
		"origin with extra segments": {"origin": radURL + "/z6MksFqXN3Yhqk8pTJdUGLwATkRfQvwZXPqR2qMEhbS9wzpT/extra"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			isolateGitConfig(t)
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FORGE_HOST", "")
			config.ResetCache()
			t.Cleanup(config.ResetCache)
			restoreRemote(t)
			UseDefaultRemote()
			oldH := hostOverride
			t.Cleanup(func() { hostOverride = oldH })
			hostOverride = ""

			mustGit(t, "init", "-q")
			for n, u := range remotes {
				mustGit(t, "remote", "add", n, u)
			}

			if got := Domain(""); got != "github.com" {
				t.Errorf("Domain(\"\") = %q, want the github.com default", got)
			}
		})
	}
}

func TestRemoteURLUsesTheOnlyRemoteWhenOriginIsMissing(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	tests := []struct {
		name     string
		remotes  []string
		urls     []string
		remote   string
		wantName string
		wantURL  string
		wantErr  string
	}{
		{
			name:     "sole remote with another name",
			remotes:  []string{"upstream"},
			urls:     []string{"git@github.com:owner/repo.git"},
			wantName: "upstream",
			wantURL:  "git@github.com:owner/repo.git",
		},
		{
			name:     "origin still wins over other remotes",
			remotes:  []string{"origin", "upstream"},
			urls:     []string{"git@github.com:owner/repo.git", "git@github.com:other/repo.git"},
			wantName: "origin",
			wantURL:  "git@github.com:owner/repo.git",
		},
		{
			name:     "rad remote still wins when it is the only remote",
			remotes:  []string{"rad"},
			urls:     []string{"rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5"},
			wantName: "rad",
			wantURL:  "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5",
		},
		{
			name:     "rad remote is preferred over a second ordinary remote",
			remotes:  []string{"rad", "upstream"},
			urls:     []string{"rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5", "git@github.com:owner/repo.git"},
			wantName: "rad",
			wantURL:  "rad://z3gqcJUoA1n9HaHKufZs5FCSGazv5",
		},
		{
			name:     "a remote name with a non-breaking space is one remote",
			remotes:  []string{"up\u00a0stream"},
			urls:     []string{"git@github.com:owner/repo.git"},
			wantName: "up\u00a0stream",
			wantURL:  "git@github.com:owner/repo.git",
		},
		{
			name:    "several ordinary remotes need an explicit choice",
			remotes: []string{"upstream", "mirror"},
			urls:    []string{"git@github.com:owner/repo.git", "git@github.com:other/repo.git"},
			wantErr: "several remotes",
		},
		{
			name:    "no remotes keeps the origin error",
			wantErr: `reading remote "origin"`,
		},
		{
			name:    "a chosen origin is not replaced by the only remote",
			remotes: []string{"upstream"},
			urls:    []string{"git@github.com:owner/repo.git"},
			remote:  "origin",
			wantErr: `reading remote "origin"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			isolateGitConfig(t)
			restoreRemote(t)
			UseDefaultRemote()
			SetRemote(tt.remote)

			mustGit(t, "init", "-q")
			for i, name := range tt.remotes {
				mustGit(t, "remote", "add", name, tt.urls[i])
			}

			name, got, err := remoteURL()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("remoteURL() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || name != tt.wantName || got != tt.wantURL {
				t.Fatalf("remoteURL() = %q, %q, %v, want %q, %q", name, got, err, tt.wantName, tt.wantURL)
			}
		})
	}
}

func TestSetRemoteMarksChoice(t *testing.T) {
	restoreRemote(t)

	UseDefaultRemote()
	if remoteName != "origin" || remoteChosen {
		t.Errorf("UseDefaultRemote: remote %q chosen %v, want origin and false", remoteName, remoteChosen)
	}
	SetRemote("origin")
	if !remoteChosen {
		t.Error("SetRemote(\"origin\") should count as a choice")
	}
}

// isolateGitConfig keeps the developer's git config, such as url.*.insteadOf
// rules, away from the resolver's own git calls.
func isolateGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
}

func restoreRemote(t *testing.T) {
	t.Helper()
	oldName, oldChosen := remoteName, remoteChosen
	t.Cleanup(func() { remoteName, remoteChosen = oldName, oldChosen })
}

// A token command may prompt or block, so it must only run for its own host.
func TestNewClientRunsOnlyOwnTokenCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	clearTokenEnv(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	if err := os.MkdirAll(filepath.Join(dir, "forge"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "[codefloe.com]\ntoken-cmd = echo x >> '" + marker + "'; echo secret\n"
	if err := os.WriteFile(filepath.Join(dir, "forge", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	newClient("github.com")
	if _, err := os.Stat(marker); err == nil {
		t.Error("the codefloe.com token command ran for github.com")
	}
	newClient("codefloe.com")
	if _, err := os.Stat(marker); err != nil {
		t.Error("the codefloe.com token command did not run for codefloe.com")
	}
}

// --forge-type arbinel selects the backend for hosts detection can't tell from
// Forgejo, and codefloe.com uses it by default.
func TestArbinelBackendSelected(t *testing.T) {
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())

	if _, ok := forgeForType("arbinel", "https://git.example.com", "", nil).(forges.IssueMover); !ok {
		t.Error("type arbinel: forge does not implement IssueMover")
	}
	if _, ok := forgeForType("forgejo", "https://git.example.com", "", nil).(forges.IssueMover); ok {
		t.Error("type forgejo: forge implements IssueMover")
	}
	f, err := newClient("codefloe.com").ForgeFor("codefloe.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.(forges.IssueMover); !ok {
		t.Error("codefloe.com: forge does not implement IssueMover")
	}
}
