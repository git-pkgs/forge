package cli

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/git-pkgs/forge/internal/config"
)

func credentialConfig() *config.Config {
	return &config.Config{Domains: map[string]config.DomainSection{
		"github.com":         {Token: "ghp_stored"},
		"gitea.example:3000": {Token: "gitea_stored"},
		"cmd.example":        {TokenExec: "echo cmd_token"},
		"failing.example":    {TokenExec: "exit 1"},
		"nocreds.example":    {Type: "gitea"},
		"newline.example":    {Token: "bad\ntoken"},
	}}
}

func TestParseCredentialRequest(t *testing.T) {
	in := "protocol=https\nhost=github.com\n\nignored=after-blank-line\n"
	got := parseCredentialRequest(strings.NewReader(in))
	if got["protocol"] != "https" || got["host"] != "github.com" {
		t.Errorf("parsed = %v, want protocol and host", got)
	}
	if _, ok := got["ignored"]; ok {
		t.Errorf("parsed = %v, want parsing to stop at the blank line", got)
	}
	got = parseCredentialRequest(strings.NewReader("no-equals-sign\nhost=a=b\n"))
	if got["host"] != "a=b" {
		t.Errorf("host = %q, want the value to keep later = signs", got["host"])
	}
}

func TestCredentialForAnswersForTheMatchingHost(t *testing.T) {
	cfg := credentialConfig()
	got, err := credentialFor(cfg, map[string]string{"protocol": "https", "host": "github.com"})
	if err != nil {
		t.Fatalf("credentialFor: %v", err)
	}
	if got == nil || got.Password != "ghp_stored" || got.Username == "" {
		t.Fatalf("credential = %+v, want the stored token with a username", got)
	}

	// Host names are case-insensitive.
	got, err = credentialFor(cfg, map[string]string{"protocol": "https", "host": "GitHub.COM"})
	if err != nil || got == nil || got.Password != "ghp_stored" {
		t.Fatalf("credential = %+v, %v, want a case-insensitive match", got, err)
	}

	// A username already in the URL is kept.
	got, err = credentialFor(cfg, map[string]string{"protocol": "https", "host": "github.com", "username": "alice"})
	if err != nil || got == nil || got.Username != "alice" {
		t.Fatalf("credential = %+v, %v, want the requested username kept", got, err)
	}

	// A host with a port matches only with that port.
	got, err = credentialFor(cfg, map[string]string{"protocol": "https", "host": "gitea.example:3000"})
	if err != nil || got == nil || got.Password != "gitea_stored" {
		t.Fatalf("credential = %+v, %v, want the port-qualified host to match", got, err)
	}
}

func TestCredentialForPicksTheUsernameByForgeType(t *testing.T) {
	tests := []struct {
		name     string
		host     string // defaults to git.example
		section  config.DomainSection
		username string // username Git already has from the URL
		wantUser string
		wantPass string
		wantNone bool
	}{
		{name: "github keeps the default username", section: config.DomainSection{Token: "ghp_x", UserType: "github"}, wantUser: "x-access-token", wantPass: "ghp_x"},
		{name: "no type keeps the default username", section: config.DomainSection{Token: "tok"}, wantUser: "x-access-token", wantPass: "tok"},
		{name: "a type from a project file does not count", section: config.DomainSection{Token: "alice:s3cret", Type: "gerrit"}, wantUser: "x-access-token", wantPass: "alice:s3cret"},
		{name: "bitbucket uses its token username", section: config.DomainSection{Token: "bb_tok", UserType: "bitbucket"}, wantUser: "x-token-auth", wantPass: "bb_tok"},
		{name: "bitbucket replaces a username from the URL", section: config.DomainSection{Token: "bb_tok", UserType: "bitbucket"}, username: "alice", wantUser: "x-token-auth", wantPass: "bb_tok"},
		{name: "bitbucket.org needs no type line", host: "bitbucket.org", section: config.DomainSection{Token: "bb_tok"}, username: "alice", wantUser: "x-token-auth", wantPass: "bb_tok"},
		{name: "a project type does not make a host bitbucket", section: config.DomainSection{Token: "bb_tok", Type: "bitbucket"}, wantUser: "x-access-token", wantPass: "bb_tok"},
		{name: "gitlab", section: config.DomainSection{Token: "glpat_x", UserType: "gitlab"}, wantUser: "x-access-token", wantPass: "glpat_x"},
		{name: "gitea", section: config.DomainSection{Token: "gt_x", UserType: "gitea"}, wantUser: "x-access-token", wantPass: "gt_x"},
		{name: "forgejo", section: config.DomainSection{Token: "fj_x", UserType: "forgejo"}, wantUser: "x-access-token", wantPass: "fj_x"},
		{name: "gerrit splits user and password", section: config.DomainSection{Token: "alice:s3cret", UserType: "gerrit"}, wantUser: "alice", wantPass: "s3cret"},
		{name: "gerrit keeps colons in the password", section: config.DomainSection{Token: "alice:s3:cret", UserType: "gerrit"}, wantUser: "alice", wantPass: "s3:cret"},
		{name: "gerrit accepts the matching URL username", section: config.DomainSection{Token: "alice:s3cret", UserType: "gerrit"}, username: "alice", wantUser: "alice", wantPass: "s3cret"},
		{name: "gerrit stays silent for another username", section: config.DomainSection{Token: "alice:s3cret", UserType: "gerrit"}, username: "bob", wantNone: true},
		{name: "gerrit stays silent for a token without a user", section: config.DomainSection{Token: "bearer_only", UserType: "gerrit"}, wantNone: true},
		{name: "the type is matched without regard to case", section: config.DomainSection{Token: "alice:s3cret", UserType: "Gerrit"}, wantUser: "alice", wantPass: "s3cret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := tt.host
			if host == "" {
				host = "git.example"
			}
			cfg := &config.Config{Domains: map[string]config.DomainSection{host: tt.section}}
			req := map[string]string{"protocol": "https", "host": host}
			if tt.username != "" {
				req["username"] = tt.username
			}
			got, err := credentialFor(cfg, req)
			if err != nil {
				t.Fatalf("credentialFor: %v", err)
			}
			if tt.wantNone {
				if got != nil {
					t.Fatalf("credential = %+v, want none", got)
				}
				return
			}
			if got == nil || got.Username != tt.wantUser || got.Password != tt.wantPass {
				t.Fatalf("credential = %+v, want %s / %s", got, tt.wantUser, tt.wantPass)
			}
		})
	}
}

func TestCredentialForNeverAnswersForAnotherHost(t *testing.T) {
	cfg := credentialConfig()
	for _, host := range []string{
		"github.com.evil.com",
		"evilgithub.com",
		"sub.github.com",
		"github.com:8443",
		"gitea.example",
		"gitea.example:3001",
		"gitea.example:3000.evil.com",
		"",
	} {
		got, err := credentialFor(cfg, map[string]string{"protocol": "https", "host": host})
		if err != nil || got != nil {
			t.Errorf("host %q: credential = %+v, %v, want no answer", host, got, err)
		}
	}
}

func TestCredentialForNeedsHTTPS(t *testing.T) {
	cfg := credentialConfig()
	for _, proto := range []string{"http", "ssh", "git", "HTTPS", "https ", ""} {
		got, err := credentialFor(cfg, map[string]string{"protocol": proto, "host": "github.com"})
		if err != nil || got != nil {
			t.Errorf("protocol %q: credential = %+v, %v, want no answer", proto, got, err)
		}
	}
}

func TestCredentialForIgnoresEnvironmentTokens(t *testing.T) {
	t.Setenv("FORGE_TOKEN", "env_forge_token")
	t.Setenv("GITHUB_TOKEN", "env_github_token")
	t.Setenv("GH_TOKEN", "env_gh_token")

	// A host with no stored credentials gets no answer, however many env tokens are set.
	cfg := credentialConfig()
	for _, host := range []string{"nocreds.example", "gitlab.com", "unknown.example"} {
		got, err := credentialFor(cfg, map[string]string{"protocol": "https", "host": host})
		if err != nil || got != nil {
			t.Errorf("host %q: credential = %+v, %v, want env tokens ignored", host, got, err)
		}
	}

	// The stored token wins over the env token for a host that has one.
	got, err := credentialFor(cfg, map[string]string{"protocol": "https", "host": "github.com"})
	if err != nil || got == nil || got.Password != "ghp_stored" {
		t.Fatalf("credential = %+v, %v, want the stored token, not an env token", got, err)
	}
}

func TestCredentialForTokenCommand(t *testing.T) {
	cfg := credentialConfig()
	got, err := credentialFor(cfg, map[string]string{"protocol": "https", "host": "cmd.example"})
	if err != nil || got == nil || got.Password != "cmd_token" {
		t.Fatalf("credential = %+v, %v, want the trimmed command output", got, err)
	}

	// A failing command is an error, and the password stays empty.
	got, err = credentialFor(cfg, map[string]string{"protocol": "https", "host": "failing.example"})
	if err == nil || (got != nil && got.Password != "") {
		t.Fatalf("credential = %+v, %v, want an error for a failing token command", got, err)
	}

	// A command for a host that was not asked about is never run: it would fail.
	got, err = credentialFor(cfg, map[string]string{"protocol": "https", "host": "github.com"})
	if err != nil || got == nil {
		t.Fatalf("credential = %+v, %v, want the other host's failing command left alone", got, err)
	}
}

func TestCredentialForRejectsATokenThatCouldInjectKeys(t *testing.T) {
	cfg := credentialConfig()
	for _, token := range []string{"bad\ntoken", "bad\rtoken", "bad\x00token", ""} {
		cfg.Domains["newline.example"] = config.DomainSection{Token: token}
		got, _ := credentialFor(cfg, map[string]string{"protocol": "https", "host": "newline.example"})
		if got != nil {
			t.Errorf("token %q: credential = %+v, want none", token, got)
		}
	}
}

func writeForgeConfig(t *testing.T, contents string) {
	t.Helper()
	configHome := t.TempDir()
	dir := filepath.Join(configHome, "forge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FORGE_HOST", "")
	config.ResetCache()
	t.Cleanup(config.ResetCache)
}

func runAuthCmd(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	resetCmd(rootCmd)
	t.Cleanup(func() {
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
		rootCmd.SetIn(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
	var out bytes.Buffer
	rootCmd.SetIn(strings.NewReader(stdin))
	rootCmd.SetOut(&out)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs(append([]string{"auth"}, args...))
	err := rootCmd.Execute()
	return out.String(), err
}

func TestAuthGitCredentialGet(t *testing.T) {
	writeForgeConfig(t, "[github.com]\ntoken = ghp_stored\n")

	out, err := runAuthCmd(t, "protocol=https\nhost=github.com\n\n", "git-credential", "get")
	if err != nil {
		t.Fatalf("git-credential get: %v", err)
	}
	if !strings.Contains(out, "password=ghp_stored\n") || !strings.Contains(out, "username=") {
		t.Errorf("output = %q, want username and password lines", out)
	}

	out, err = runAuthCmd(t, "protocol=https\nhost=github.com.evil.com\n\n", "git-credential", "get")
	if err != nil || out != "" {
		t.Errorf("output = %q, %v, want nothing for another host", out, err)
	}
}

func TestAuthGitCredentialStoreAndEraseDoNothing(t *testing.T) {
	writeForgeConfig(t, "[github.com]\ntoken = ghp_stored\n")

	for _, op := range []string{"store", "erase"} {
		out, err := runAuthCmd(t, "protocol=https\nhost=github.com\nusername=alice\npassword=pw\n\n", "git-credential", op)
		if err != nil || out != "" {
			t.Errorf("%s: output = %q, %v, want nothing", op, out, err)
		}
	}
	// The stored token is untouched.
	out, err := runAuthCmd(t, "protocol=https\nhost=github.com\n\n", "git-credential", "get")
	if err != nil || !strings.Contains(out, "password=ghp_stored\n") {
		t.Errorf("after store/erase: output = %q, %v, want the original token", out, err)
	}
}

func TestAuthGitCredentialRejectsAnUnknownOperation(t *testing.T) {
	writeForgeConfig(t, "[github.com]\ntoken = ghp_stored\n")
	if _, err := runAuthCmd(t, "", "git-credential", "bogus"); err == nil {
		t.Fatal("expected an error for an unknown operation")
	}
}

func globalHelpers(t *testing.T, file string) string {
	t.Helper()
	cmd := exec.Command("git", "config", "--file", file, "--get-regexp", `^credential\..*\.helper$`)
	out, _ := cmd.Output() // exit status 1 means no matches
	return strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
}

func helperValues(t *testing.T, file, key string) []string {
	t.Helper()
	out, err := exec.Command("git", "config", "--file", file, "--get-all", key).Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "\n")
}

func TestSetupGitHosts(t *testing.T) {
	cfg := credentialConfig()
	cfg.Domains["[::1]:3000"] = config.DomainSection{Token: "t"}
	cfg.Domains["bad host"] = config.DomainSection{Token: "t"}
	got := strings.Join(setupGitHosts(cfg), ",")
	want := "cmd.example,failing.example,gitea.example:3000,github.com,newline.example"
	if got != want {
		t.Errorf("hosts = %s, want %s", got, want)
	}
}

func TestAuthSetupGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	writeForgeConfig(t, "[github.com]\ntoken = ghp_stored\n\n[gitea.example:3000]\ntoken-cmd = echo t\n\n[nocreds.example]\ntype = gitea\n")
	global := filepath.Join(t.TempDir(), "global.gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// A helper the user already has for the host must stay.
	if out, err := exec.Command("git", "config", "--file", global, "credential.https://github.com.helper", "manager").CombinedOutput(); err != nil {
		t.Fatalf("seeding: %v %s", err, out)
	}

	if _, err := runAuthCmd(t, "", "setup-git"); err != nil {
		t.Fatalf("setup-git: %v", err)
	}
	// Running it again must not add a second entry.
	if _, err := runAuthCmd(t, "", "setup-git"); err != nil {
		t.Fatalf("setup-git again: %v", err)
	}

	// An empty value resets the helper list for the host, so Git does not hand
	// the token to the helpers listed before it (a keychain or a plaintext
	// store); forge comes last. The user's own entry stays in the file.
	if got, want := helperValues(t, global, "credential.https://github.com.helper"), []string{"manager", "", "!forge auth git-credential"}; !slices.Equal(got, want) {
		t.Errorf("github.com helpers = %q, want %q", got, want)
	}
	if got, want := helperValues(t, global, "credential.https://gitea.example:3000.helper"), []string{"", "!forge auth git-credential"}; !slices.Equal(got, want) {
		t.Errorf("gitea.example:3000 helpers = %q, want %q", got, want)
	}
	got := globalHelpers(t, global)
	if strings.Contains(got, "nocreds.example") {
		t.Errorf("a host without stored credentials was registered:\n%s", got)
	}
	if strings.Contains(got, "credential.helper") {
		t.Errorf("the global helper for every host was changed:\n%s", got)
	}
}

func TestAuthSetupGitAddsTheResetToAnEarlierSetup(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	writeForgeConfig(t, "[github.com]\ntoken = ghp_stored\n")
	global := filepath.Join(t.TempDir(), "global.gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// What an earlier forge left behind: its helper after the user's, no reset.
	for _, v := range []string{"osxkeychain", "!forge auth git-credential"} {
		if out, err := exec.Command("git", "config", "--file", global, "--add", "credential.https://github.com.helper", v).CombinedOutput(); err != nil {
			t.Fatalf("seeding: %v %s", err, out)
		}
	}

	for i := 0; i < 2; i++ {
		if _, err := runAuthCmd(t, "", "setup-git"); err != nil {
			t.Fatalf("setup-git run %d: %v", i+1, err)
		}
	}
	// Two runs end the same way: the reset, then forge, once.
	want := []string{"osxkeychain", "!forge auth git-credential", "", "!forge auth git-credential"}
	if got := helperValues(t, global, "credential.https://github.com.helper"); !slices.Equal(got, want) {
		t.Errorf("helpers = %q, want %q", got, want)
	}
}

func TestAuthSetupGitDomainFlag(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	writeForgeConfig(t, "[github.com]\ntoken = ghp_stored\n\n[gitea.example:3000]\ntoken = t\n")
	global := filepath.Join(t.TempDir(), "global.gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	if _, err := runAuthCmd(t, "", "setup-git", "--domain", "github.com"); err != nil {
		t.Fatalf("setup-git --domain: %v", err)
	}
	got := globalHelpers(t, global)
	if !strings.Contains(got, "https://github.com.helper") || strings.Contains(got, "gitea.example") {
		t.Errorf("config = %q, want only github.com", got)
	}

	if _, err := runAuthCmd(t, "", "setup-git", "--domain", "nocreds.example"); err == nil {
		t.Error("expected an error for a domain with no stored credentials")
	}
}
