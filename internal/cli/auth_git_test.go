package cli

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/resolve"
)

const gitTestConfig = `[github.com]
token = gh_tok

[gitlab.example.com]
type = gitlab
token = gl_tok

[forgejo.example.com]
type = forgejo
token-cmd = echo fj_tok

[plain.example.com]
type = gitea
scheme = http
token = plain_tok

[gerrit.example.com]
type = gerrit
token = alice:http_pw

[tangled.example.com]
type = tangled
token = tg_tok

[untyped.example.com]
token = un_tok
`

// setupGitAuthTest writes a user config, clears every token variable and
// points git's global config at an empty temp file, which it returns.
func setupGitAuthTest(t *testing.T, cfg string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "forge"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "forge", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{
		"FORGE_TOKEN", "FORGE_HOST", "GITHUB_TOKEN", "GH_TOKEN", "GITLAB_TOKEN", "GLAB_TOKEN",
		"FORGEJO_TOKEN", "GITEA_TOKEN", "CODEFLOE_TOKEN", "BITBUCKET_TOKEN", "TANGLED_TOKEN", "UPSTREAM_TOKEN",
	} {
		t.Setenv(v, "")
	}
	// No project .forge file should be picked up from the working tree.
	t.Chdir(t.TempDir())
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	gitConfig := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	old := forgeExecutable
	forgeExecutable = func() (string, error) { return "/opt/forge test/forge", nil }
	t.Cleanup(func() { forgeExecutable = old })

	return gitConfig
}

func TestGitCredentialGet(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		input string
		want  string
	}{
		{
			name:  "github token from config",
			input: "protocol=https\nhost=github.com\n\n",
			want:  "username=x-access-token\npassword=gh_tok\n",
		},
		{
			name:  "host is case-insensitive and extra keys are ignored",
			input: "capability[]=authtype\nprotocol=https\nhost=GitHub.com\npath=a/b.git\nwwwauth[]=Basic realm=\"x\"\n",
			want:  "username=x-access-token\npassword=gh_tok\n",
		},
		{
			name:  "gitlab uses oauth2",
			input: "protocol=https\nhost=gitlab.example.com\n",
			want:  "username=oauth2\npassword=gl_tok\n",
		},
		{
			name:  "token command",
			input: "protocol=https\nhost=forgejo.example.com\n",
			want:  "username=x-access-token\npassword=fj_tok\n",
		},
		{
			name:  "username from the remote URL is kept",
			input: "protocol=https\nhost=forgejo.example.com\nusername=michael\n",
			want:  "username=michael\npassword=fj_tok\n",
		},
		{
			name:  "untyped host",
			input: "protocol=https\nhost=untyped.example.com\n",
			want:  "username=oauth2\npassword=un_tok\n",
		},
		{
			name:  "gerrit token is split",
			input: "protocol=https\nhost=gerrit.example.com\n",
			want:  "username=alice\npassword=http_pw\n",
		},
		{
			name:  "gerrit with someone else's username",
			input: "protocol=https\nhost=gerrit.example.com\nusername=bob\n",
			want:  "",
		},
		{
			name:  "unknown host",
			input: "protocol=https\nhost=evil.example.com\n",
			want:  "",
		},
		{
			name:  "FORGE_TOKEN is not offered to an arbitrary host",
			env:   map[string]string{"FORGE_TOKEN": "any_tok"},
			input: "protocol=https\nhost=evil.example.com\n",
			want:  "",
		},
		{
			name:  "FORGE_TOKEN applies to FORGE_HOST",
			env:   map[string]string{"FORGE_TOKEN": "any_tok", "FORGE_HOST": "https://ci.example.com"},
			input: "protocol=https\nhost=ci.example.com\n",
			want:  "username=oauth2\npassword=any_tok\n",
		},
		{
			name:  "domain variable beats config",
			env:   map[string]string{"GITHUB_TOKEN": "env_tok"},
			input: "protocol=https\nhost=github.com\n",
			want:  "username=x-access-token\npassword=env_tok\n",
		},
		{
			name:  "git host alias",
			env:   map[string]string{"UPSTREAM_TOKEN": "up_tok"},
			input: "protocol=https\nhost=git.coline.app\n",
			want:  "username=x-access-token\npassword=up_tok\n",
		},
		{
			name:  "plain http is refused for an https host",
			input: "protocol=http\nhost=github.com\n",
			want:  "",
		},
		{
			name:  "plain http is allowed for a host configured as http",
			input: "protocol=http\nhost=plain.example.com\n",
			want:  "username=x-access-token\npassword=plain_tok\n",
		},
		{
			name:  "ssh",
			input: "protocol=ssh\nhost=github.com\n",
			want:  "",
		},
		{
			name:  "tangled has no git token auth",
			input: "protocol=https\nhost=tangled.example.com\n",
			want:  "",
		},
		{
			name:  "no host",
			input: "protocol=https\n",
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupGitAuthTest(t, gitTestConfig)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			var out bytes.Buffer
			if err := gitCredentialGet(strings.NewReader(tt.input), &out); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out.String() != tt.want {
				t.Errorf("got %q, want %q", out.String(), tt.want)
			}
		})
	}
}

func TestGitCredentialRejectsMultilineToken(t *testing.T) {
	setupGitAuthTest(t, "[github.com]\ntoken = x\n")
	t.Setenv("GITHUB_TOKEN", "a\nhost=evil.example.com")

	var out bytes.Buffer
	err := gitCredentialGet(strings.NewReader("protocol=https\nhost=github.com\n"), &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("expected an error and no output, got err=%v out=%q", err, out.String())
	}
}

func runAuth(t *testing.T, args ...string) error {
	t.Helper()
	resetCmd(rootCmd)
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs(append([]string{"auth"}, args...))
	return rootCmd.Execute()
}

// helpersFor returns the credential helpers git has for a URL, one per line.
func helpersFor(t *testing.T, url string) string {
	t.Helper()
	return gitOutputGlobal(t, "config", "--global", "--get-all", "credential."+url+".helper")
}

func gitOutputGlobal(t *testing.T, args ...string) string {
	t.Helper()
	out, err := gitCommand(args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\n")
}

const wantHelper = "\n!'/opt/forge test/forge' auth git-credential"

func TestAuthSetupGitAllDomains(t *testing.T) {
	gitConfig := setupGitAuthTest(t, gitTestConfig)

	// Run twice: the result must not accumulate.
	for range 2 {
		if err := runAuth(t, "setup-git"); err != nil {
			t.Fatalf("setup-git: %v", err)
		}
	}

	for _, url := range []string{
		"https://github.com",
		"https://gitlab.example.com",
		"https://forgejo.example.com",
		"http://plain.example.com",
		"https://gerrit.example.com",
		"https://untyped.example.com",
	} {
		// An empty first value resets helpers inherited from elsewhere.
		if got := helpersFor(t, url); got != wantHelper {
			t.Errorf("%s helpers = %q, want %q", url, got, wantHelper)
		}
	}
	for _, url := range []string{"https://tangled.example.com", "https://gitlab.com", "https://plain.example.com"} {
		if got := helpersFor(t, url); got != "" {
			t.Errorf("%s should not be configured, got %q", url, got)
		}
	}

	data, err := os.ReadFile(gitConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"gh_tok", "gl_tok", "plain_tok", "http_pw"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("git config must not contain the token %q", secret)
		}
	}
}

func TestAuthSetupGitLeavesOtherHelpersAlone(t *testing.T) {
	setupGitAuthTest(t, gitTestConfig)
	const key = "credential.https://github.com.helper"
	if err := gitCommand("config", "--global", key, "!gh auth git-credential").Run(); err != nil {
		t.Fatal(err)
	}

	if err := runAuth(t, "setup-git"); err != nil {
		t.Fatalf("setup-git: %v", err)
	}
	if got := helpersFor(t, "https://github.com"); got != "!gh auth git-credential" {
		t.Errorf("existing helper was changed to %q", got)
	}
	if got := helpersFor(t, "https://gitlab.example.com"); got != wantHelper {
		t.Errorf("other hosts should still be configured, got %q", got)
	}

	// Naming the domain replaces it.
	if err := runAuth(t, "setup-git", "--domain", "GitHub.com"); err != nil {
		t.Fatalf("setup-git --domain: %v", err)
	}
	if got := helpersFor(t, "https://github.com"); got != wantHelper {
		t.Errorf("helpers = %q, want %q", got, wantHelper)
	}
}

func TestAuthSetupGitErrors(t *testing.T) {
	tests := []struct {
		name    string
		cfg     string
		args    []string
		wantErr string
	}{
		{name: "nothing authenticated", cfg: "", args: []string{"setup-git"}, wantErr: "forge auth login"},
		{name: "domain without a token", cfg: gitTestConfig, args: []string{"setup-git", "--domain", "nope.example.com"}, wantErr: "no token for nope.example.com"},
		{name: "tangled", cfg: gitTestConfig, args: []string{"setup-git", "--domain", "tangled.example.com"}, wantErr: "tangled host"},
		{name: "url instead of host", cfg: gitTestConfig, args: []string{"setup-git", "--domain", "https://github.com/"}, wantErr: "invalid domain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gitConfig := setupGitAuthTest(t, tt.cfg)
			err := runAuth(t, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if data, _ := os.ReadFile(gitConfig); len(data) != 0 {
				t.Errorf("git config should be untouched, got:\n%s", data)
			}
		})
	}
}

// A login driven entirely by flags never touches git's config.
func TestAuthLoginWithFlagsLeavesGitAlone(t *testing.T) {
	gitConfig := setupGitAuthTest(t, "")
	if err := runAuth(t, "login", "--domain", "gitea.example.com", "--token", "tok", "--type", "gitea"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if data, _ := os.ReadFile(gitConfig); len(data) != 0 {
		t.Errorf("git config should be untouched, got:\n%s", data)
	}
}

func TestOfferGitSetup(t *testing.T) {
	tests := []struct {
		answer string
		want   string
	}{
		{answer: "\n", want: wantHelper},
		{answer: "y\n", want: wantHelper},
		{answer: "n\n", want: ""},
		{answer: "", want: wantHelper}, // EOF takes the default
	}
	for _, tt := range tests {
		t.Run(strings.TrimSpace(tt.answer), func(t *testing.T) {
			setupGitAuthTest(t, gitTestConfig)
			offerGitSetup(t.Context(), bufioReader(tt.answer), "Forgejo.example.com")
			if got := helpersFor(t, "https://forgejo.example.com"); got != tt.want {
				t.Errorf("helpers = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGitCredentialHelperQuoting(t *testing.T) {
	old := forgeExecutable
	t.Cleanup(func() { forgeExecutable = old })

	tests := []struct{ path, want string }{
		{"/usr/local/bin/forge", "!/usr/local/bin/forge auth git-credential"},
		{"/Users/a b/forge", "!'/Users/a b/forge' auth git-credential"},
		{"/Users/o'brien/forge", `!'/Users/o'\''brien/forge' auth git-credential`},
	}
	for _, tt := range tests {
		forgeExecutable = func() (string, error) { return tt.path, nil }
		got, err := gitCredentialHelper()
		if err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.path, got, tt.want)
		}
	}
}

func gitCommand(args ...string) *exec.Cmd {
	return exec.Command("git", args...)
}

func bufioReader(s string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(s))
}

func TestGitCredentialGetReadOnly(t *testing.T) {
	setupGitAuthTest(t, gitTestConfig)
	resolve.SetReadOnly(true)
	t.Cleanup(func() { resolve.SetReadOnly(false) })

	var out bytes.Buffer
	if err := gitCredentialGet(strings.NewReader("protocol=https\nhost=github.com\n"), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("read-only mode must not hand out a token, got %q", out.String())
	}
	if env := forgeGitEnv(); env != nil {
		t.Errorf("read-only mode must leave git's environment alone, got %d entries", len(env))
	}
}

// A host written to trick a helper into answering for a different one must
// match nothing.
func TestGitCredentialGetCraftedHosts(t *testing.T) {
	for _, host := range []string{
		"github.com\r",
		"github.com\rhost=evil.example.com",
		"github.com ",
		" github.com",
		"github.com:443",
		"github.com.evil.example.com",
		"evil.example.com/github.com",
		"evil.example.com@github.com",
		"github.com@evil.example.com",
		"github.com\x00",
		"https://github.com",
	} {
		setupGitAuthTest(t, gitTestConfig)
		var out bytes.Buffer
		if err := gitCredentialGet(strings.NewReader("protocol=https\nhost="+host+"\n"), &out); err != nil {
			t.Fatalf("%q: %v", host, err)
		}
		if out.Len() != 0 {
			t.Errorf("host %q got credentials: %q", host, out.String())
		}
	}
}

func TestGitCredentialEnv(t *testing.T) {
	setupGitAuthTest(t, gitTestConfig)

	base := []string{"HOME=/h", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=x"}
	env := gitCredentialEnv(base, []string{"github.com", "plain.example.com"})

	const helper = "!'/opt/forge test/forge' auth git-credential"
	want := append(slices.Clone(base),
		"GIT_CONFIG_KEY_1=credential.https://github.com.helper", "GIT_CONFIG_VALUE_1=",
		"GIT_CONFIG_KEY_2=credential.https://github.com.helper", "GIT_CONFIG_VALUE_2="+helper,
		"GIT_CONFIG_KEY_3=credential.http://plain.example.com.helper", "GIT_CONFIG_VALUE_3=",
		"GIT_CONFIG_KEY_4=credential.http://plain.example.com.helper", "GIT_CONFIG_VALUE_4="+helper,
		"GIT_CONFIG_COUNT=5",
	)
	if !slices.Equal(env, want) {
		t.Errorf("env =\n%s\nwant\n%s", strings.Join(env, "\n"), strings.Join(want, "\n"))
	}
	if len(base) != 4 {
		t.Error("base was modified")
	}
	for _, kv := range env {
		if strings.Contains(kv, "gh_tok") || strings.Contains(kv, "plain_tok") {
			t.Errorf("environment must not carry a token: %s", kv)
		}
	}

	if got := gitCredentialEnv(base, nil); !slices.Equal(got, base) {
		t.Error("no domains should leave the environment unchanged")
	}
}

// The injected environment has to win over helpers in git's own config, for
// the named host only. A script stands in for forge.
func TestGitCredentialEnvWithRealGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the helper")
	}
	setupGitAuthTest(t, gitTestConfig)

	dir := t.TempDir()
	fake := filepath.Join(dir, "forge")
	script := "#!/bin/sh\ncat >/dev/null\necho username=from-forge\necho password=forge-secret\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	forgeExecutable = func() (string, error) { return fake, nil }

	other := filepath.Join(dir, "other")
	otherScript := "#!/bin/sh\ncat >/dev/null\necho username=from-other\necho password=other-secret\n"
	if err := os.WriteFile(other, []byte(otherScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := gitCommand("config", "--global", "credential.helper", other).Run(); err != nil {
		t.Fatal(err)
	}

	fill := func(host string) string {
		cmd := gitCommand("credential", "fill")
		cmd.Env = append(gitCredentialEnv(os.Environ(), []string{"github.com"}), "GIT_TERMINAL_PROMPT=0")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git credential fill for %s: %v", host, err)
		}
		return string(out)
	}

	if got := fill("github.com"); !strings.Contains(got, "password=forge-secret") {
		t.Errorf("github.com should be answered by forge, got:\n%s", got)
	}
	if got := fill("elsewhere.example.com"); !strings.Contains(got, "password=other-secret") {
		t.Errorf("other hosts should keep their own helper, got:\n%s", got)
	}
}

func TestUserGitEnv(t *testing.T) {
	helperKeys := func(env []string) []string {
		var keys []string
		for _, kv := range env {
			if _, v, ok := strings.Cut(kv, "=credential."); ok && !slices.Contains(keys, v) {
				keys = append(keys, v)
			}
		}
		return keys
	}

	t.Run("every authenticated host by default", func(t *testing.T) {
		setupGitAuthTest(t, gitTestConfig)
		env, err := userGitEnv(nil, "")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"https://forgejo.example.com.helper", "https://gerrit.example.com.helper", "https://github.com.helper",
			"https://gitlab.example.com.helper", "http://plain.example.com.helper", "https://untyped.example.com.helper",
		}
		if got := helperKeys(env); !slices.Equal(got, want) {
			t.Errorf("hosts = %v, want %v", got, want)
		}
	})

	t.Run("host restricts to one", func(t *testing.T) {
		setupGitAuthTest(t, gitTestConfig)
		env, err := userGitEnv(nil, "https://GitLab.example.com/")
		if err != nil {
			t.Fatal(err)
		}
		if got := helperKeys(env); !slices.Equal(got, []string{"https://gitlab.example.com.helper"}) {
			t.Errorf("hosts = %v", got)
		}
		if !slices.Contains(env, "FORGE_HOST=https://GitLab.example.com/") {
			t.Errorf("FORGE_HOST should be passed on to the helper: %v", env)
		}
	})

	t.Run("host without a token", func(t *testing.T) {
		setupGitAuthTest(t, gitTestConfig)
		if _, err := userGitEnv(nil, "nope.example.com"); err == nil || !strings.Contains(err.Error(), "no token for nope.example.com") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("host makes FORGE_TOKEN usable", func(t *testing.T) {
		setupGitAuthTest(t, gitTestConfig)
		t.Setenv("FORGE_TOKEN", "any_tok")
		env, err := userGitEnv(nil, "ci.example.com")
		if err != nil {
			t.Fatal(err)
		}
		if got := helperKeys(env); !slices.Equal(got, []string{"https://ci.example.com.helper"}) {
			t.Errorf("hosts = %v", got)
		}
		if os.Getenv("FORGE_HOST") != "" {
			t.Error("FORGE_HOST leaked into forge's own environment")
		}
	})

	t.Run("FORGE_TOKEN alone names no host", func(t *testing.T) {
		setupGitAuthTest(t, "")
		t.Setenv("FORGE_TOKEN", "any_tok")
		env, err := userGitEnv(nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(env) != 0 {
			t.Errorf("expected no injection, got %v", env)
		}
	})
}

func TestGitCommandPassthrough(t *testing.T) {
	setupGitAuthTest(t, gitTestConfig)
	t.Cleanup(func() {
		resetCmd(rootCmd)
		flagHost = ""
		resolve.ResetHost()
		resolve.SetReadOnly(false)
	})
	run := func(args ...string) (string, error) {
		resetCmd(rootCmd)
		flagHost = ""
		rootCmd.SetArgs(args)
		return captureStdout(t, rootCmd.Execute)
	}

	// Git's own flags reach git.
	out, err := run("git", "-c", "core.abbrev=7", "--version")
	if err != nil || !strings.HasPrefix(out, "git version") {
		t.Fatalf("out = %q, err = %v", out, err)
	}

	// A forge flag before "git" is forge's and is not passed on.
	out, err = run("--host", "github.com", "git", "--version")
	if err != nil || !strings.HasPrefix(out, "git version") {
		t.Fatalf("out = %q, err = %v", out, err)
	}

	// Git's exit status comes back.
	_, err = run("git", "rev-parse", "--verify", "--quiet", "refs/heads/does-not-exist")
	var ec interface{ ExitCode() int }
	if !errors.As(err, &ec) || ec.ExitCode() == 0 {
		t.Fatalf("expected git's non-zero exit status, got %v", err)
	}

	_, err = run("--read-only", "git", "--version")
	if !errors.Is(err, errReadOnlyGit) {
		t.Fatalf("expected the read-only refusal, got %v", err)
	}
}

func TestUnknownRootCommand(t *testing.T) {
	resetCmd(rootCmd)
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetArgs([]string{"rep"})
	err := rootCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), `unknown command "rep" for "forge"`) || !strings.Contains(err.Error(), "repo") {
		t.Fatalf("err = %v", err)
	}
}
