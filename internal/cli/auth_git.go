package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge/factory"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

const (
	gitCredentialArgs = "auth git-credential"
	// maxCredentialRequest bounds what the helper reads from git.
	maxCredentialRequest = 1 << 20
	schemeHTTP           = "http"
	schemeHTTPS          = "https"

	forgeTypeGerrit  = "gerrit"
	forgeTypeTangled = "tangled"
	forgeTypeRadicle = "radicle"
)

// wellKnownForgeTypes gives the forge type of the public domains forge knows
// without configuration.
var wellKnownForgeTypes = map[string]string{
	"github.com":     "github",
	"gitlab.com":     "gitlab",
	"codeberg.org":   "gitea",
	"codefloe.com":   "arbinel",
	"bitbucket.org":  "bitbucket",
	"tangled.org":    forgeTypeTangled,
	"upstream.codes": "github",
}

// forgeExecutable locates the running binary. Tests replace it.
var forgeExecutable = os.Executable

func init() {
	git.SetEnvFunc(forgeGitEnv)
	authCmd.AddCommand(authGitCredentialCmd())
	authCmd.AddCommand(authSetupGitCmd())
}

func authGitCredentialCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "git-credential <get|store|erase>",
		Short:  "Git credential helper backed by forge's stored tokens",
		Hidden: true,
		Long: `Implements git's credential helper protocol. Git runs this itself once
"forge auth setup-git" has registered it; see gitcredentials(7).

Only "get" does anything. The token belongs to forge, so "store" and
"erase" are accepted and ignored.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] != "get" {
				return nil
			}
			return gitCredentialGet(os.Stdin, cmd.OutOrStdout())
		},
	}
}

// gitCredentialGet answers one credential request from git. Writing nothing
// tells git this helper has no answer, so it moves on to the next helper or
// prompts; that is what happens for every host forge holds no token for.
func gitCredentialGet(in io.Reader, out io.Writer) error {
	// Lines end in "\n" alone. A bufio.Scanner would also strip a "\r",
	// turning a crafted host such as "github.com\r" into a real one; that
	// kind of lenient parsing is how other credential helpers have leaked
	// tokens. Any request carrying a control character gets no answer.
	data, err := io.ReadAll(io.LimitReader(in, maxCredentialRequest))
	if err != nil {
		return err
	}
	req := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			break
		}
		if strings.ContainsAny(line, "\r\x00") {
			return nil
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			req[k] = v
		}
	}

	// Git can't be limited to reads, so read-only mode withholds the token.
	if resolve.ReadOnly() {
		return nil
	}

	host := strings.ToLower(req["host"])
	if host == "" {
		return nil
	}
	domain := host
	if d, ok := factory.DefaultHostAliases()[host]; ok {
		domain = d
	}

	switch req["protocol"] {
	case schemeHTTPS:
	case schemeHTTP:
		// A token only goes out in the clear to a host the user has
		// explicitly configured as plain HTTP.
		if domainScheme(domain) != schemeHTTP {
			return nil
		}
	default:
		return nil
	}

	forgeType := gitForgeType(domain)
	if forgeType == forgeTypeTangled || forgeType == forgeTypeRadicle {
		return nil
	}

	token := resolve.GitCredentialToken(domain)
	if token == "" {
		return nil
	}

	username, password := gitCredentialPair(forgeType, req["username"], token)
	if username == "" || password == "" {
		return nil
	}
	if strings.ContainsAny(username+password, "\r\n\x00") {
		return fmt.Errorf("token for %s contains a line break and cannot be passed to git", domain)
	}

	_, err = fmt.Fprintf(out, "username=%s\npassword=%s\n", username, password)
	return err
}

// gitCredentialPair turns a forge API token into the username and password
// that forge's git-over-HTTP endpoint expects. requested is the username git
// already has from the remote URL, if any.
func gitCredentialPair(forgeType, requested, token string) (username, password string) {
	if forgeType == forgeTypeGerrit {
		// Gerrit tokens are stored as user:http_password.
		user, pass, ok := strings.Cut(token, ":")
		if !ok || (requested != "" && requested != user) {
			return "", ""
		}
		return user, pass
	}

	if requested != "" {
		return requested, token
	}
	switch forgeType {
	case "gitlab":
		return "oauth2", token
	case "bitbucket":
		return "x-token-auth", token
	case "github", "gitea", "forgejo", "arbinel":
		return "x-access-token", token
	}
	// Unknown self-hosted forge. GitLab is the only one that cares about
	// the username, and only for OAuth tokens, so use the name it wants.
	return "oauth2", token
}

// gitForgeType returns the forge type for a domain without touching the
// network: the fixed type of a well-known domain, otherwise the type from the
// user's config. A project .forge file is ignored so a repository can't change
// how a token is presented.
func gitForgeType(domain string) string {
	if t, ok := wellKnownForgeTypes[domain]; ok {
		return t
	}
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.Domains[domain].UserType
}

func domainScheme(domain string) string {
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.Domains[domain].Scheme
}

func authSetupGitCmd() *cobra.Command {
	var domains []string

	cmd := &cobra.Command{
		Use:   "setup-git",
		Short: "Let git use forge's tokens for HTTPS remotes",
		Long: `Register forge as a git credential helper, so git push, pull and clone over
HTTPS authenticate with the tokens stored by "forge auth login".

The helper is registered in your global git config for specific hosts only,
so git authenticates everywhere else as before. Without --domain, every host
forge has a token for is configured, except hosts that already have a
credential helper of their own; name those with --domain to replace it.

The token is not copied into git's config. Git asks forge for it each time,
so a new "forge auth login" or a token command takes effect immediately.
SSH remotes are unaffected.`,
		Example: `  forge auth setup-git
  forge auth setup-git --domain gitea.example.com`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			explicit := len(domains) > 0
			targets := domains
			if !explicit {
				targets = authenticatedGitDomains()
				if len(targets) == 0 {
					return fmt.Errorf("no hosts with a token; run `forge auth login` first")
				}
			}

			configured := 0
			for _, d := range targets {
				domain := strings.ToLower(strings.TrimSpace(d))
				if explicit {
					if err := checkGitDomain(domain); err != nil {
						return err
					}
				}
				done, err := setupGitDomain(cmd.Context(), domain, explicit)
				if err != nil {
					return err
				}
				if done {
					configured++
				}
			}
			if configured == 0 {
				return fmt.Errorf("nothing configured; use --domain to replace an existing credential helper")
			}
			return nil
		},
	}

	cmd.Flags().StringArrayVar(&domains, "domain", nil, "Forge domain to configure (repeatable; default: every host with a token)")
	return cmd
}

// authenticatedGitDomains lists the domains forge has a token for and whose
// git remotes can use it, without running any token command.
func authenticatedGitDomains() []string {
	seen := map[string]bool{}
	for d := range wellKnownForgeTypes {
		if resolve.DomainEnvToken(d) != "" {
			seen[d] = true
		}
	}
	if d := forgeTokenHost(); d != "" {
		seen[d] = true
	}
	if cfg, err := config.Load(); err == nil && cfg != nil {
		for d, ds := range cfg.Domains {
			if ds.Token != "" || ds.TokenExec != "" {
				seen[d] = true
			}
		}
	}

	var out []string
	for d := range seen {
		if checkGitDomain(d) == nil {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}

// checkGitDomain reports why forge can't supply git credentials for domain.
func checkGitDomain(domain string) error {
	if domain == "" {
		return fmt.Errorf("--domain cannot be empty")
	}
	if strings.ContainsAny(domain, "/ \t") {
		return fmt.Errorf("invalid domain %q: give the host only, such as gitea.example.com", domain)
	}
	switch t := gitForgeType(domain); t {
	case forgeTypeTangled, forgeTypeRadicle:
		return fmt.Errorf("%s is a %s host, which doesn't take a token for git over HTTPS", domain, t)
	}

	if !hasGitToken(domain) {
		return fmt.Errorf("no token for %s; run `forge auth login --domain %s` first", domain, domain)
	}
	return nil
}

// hasGitToken reports whether the credential helper would have a token for
// domain, without running a token command to find out.
func hasGitToken(domain string) bool {
	if resolve.DomainEnvToken(domain) != "" || forgeTokenHost() == domain {
		return true
	}
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return false
	}
	ds := cfg.Domains[domain]
	return ds.Token != "" || ds.TokenExec != ""
}

// forgeTokenHost returns the one host FORGE_TOKEN is offered to when git
// asks: the host named by FORGE_HOST. Empty when either is unset.
func forgeTokenHost() string {
	if os.Getenv("FORGE_TOKEN") == "" {
		return ""
	}
	return strings.ToLower(hostOnly(os.Getenv("FORGE_HOST")))
}

// hostOnly strips a leading http:// or https:// and any trailing slash.
func hostOnly(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	for _, prefix := range []string{"https://", "http://"} {
		if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			return s[len(prefix):]
		}
	}
	return s
}

// gitHostURLs returns the URL prefixes git uses for a domain's HTTP remotes:
// the domain itself plus any separate git host it is known to serve from.
func gitHostURLs(domain string) []string {
	scheme := schemeHTTPS
	if domainScheme(domain) == schemeHTTP {
		scheme = schemeHTTP
	}
	hosts := []string{domain}
	for alias, d := range factory.DefaultHostAliases() {
		if d == domain {
			hosts = append(hosts, alias)
		}
	}
	slices.Sort(hosts)
	for i, h := range hosts {
		hosts[i] = scheme + "://" + h
	}
	return hosts
}

// gitCredentialEnv returns base extended so that a git process started with
// it asks forge for credentials on each of domains, for that process only.
// It uses git's GIT_CONFIG_COUNT variables, which rank above the user's
// config files, and carries the helper's command line but never a token. If
// the helper can't be set up, base is returned unchanged.
func gitCredentialEnv(base, domains []string) []string {
	if len(domains) == 0 {
		return base
	}
	helper, err := gitCredentialHelper()
	if err != nil {
		return base
	}

	// Continue any numbering the caller's environment already uses.
	n := 0
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
				n = parsed
			}
		}
	}

	env := slices.Clone(base)
	add := func(key, value string) {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, value))
		n++
	}
	for _, domain := range domains {
		for _, url := range gitHostURLs(domain) {
			key := "credential." + url + ".helper"
			// As in setup-git, the empty value drops helpers that
			// would otherwise answer first or store forge's token.
			add(key, "")
			add(key, helper)
		}
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n))
}

// forgeGitEnv is the environment for the git commands forge runs on its own
// behalf, such as a clone or the push behind "pr create --push": forge's
// credentials for every host it has a token for.
func forgeGitEnv() []string {
	// Read-only mode leaves git to whatever credentials it has of its own.
	if resolve.ReadOnly() {
		return nil
	}
	return gitCredentialEnv(os.Environ(), authenticatedGitDomains())
}

// setupGitDomain registers the credential helper for a domain's git hosts.
// A host that already has some other helper is left alone unless replace is
// set. It reports whether anything was configured.
func setupGitDomain(ctx context.Context, domain string, replace bool) (bool, error) {
	helper, err := gitCredentialHelper()
	if err != nil {
		return false, err
	}

	configured := false
	for _, url := range gitHostURLs(domain) {
		key := "credential." + url + ".helper"

		if other := foreignGitHelper(ctx, key); other != "" && !replace {
			_, _ = fmt.Fprintf(os.Stderr, "Skipped %s: it already uses the credential helper %q (use --domain %s to replace it)\n", url, other, domain)
			continue
		}

		// The empty value resets the helper list for this host, so a
		// general helper such as the OS keychain neither answers first
		// with a stale password nor stores forge's token.
		if err := gitGlobalConfig(ctx, "--replace-all", key, ""); err != nil {
			return configured, err
		}
		if err := gitGlobalConfig(ctx, "--add", key, helper); err != nil {
			return configured, err
		}
		_, _ = fmt.Fprintf(os.Stderr, "Configured git to use forge credentials for %s\n", url)
		configured = true
	}
	return configured, nil
}

// ownGitHelperRE matches a helper value written by setup-git, whatever path
// forge was installed at then. Other tools use the same subcommand name
// ("gh auth git-credential"), so the binary name has to match too.
var ownGitHelperRE = regexp.MustCompile(`(^!|[/\\])forge(\.exe)?'? ` + gitCredentialArgs + `$`)

// foreignGitHelper returns a credential helper already registered under key
// that isn't forge, or "".
func foreignGitHelper(ctx context.Context, key string) string {
	out, err := exec.CommandContext(ctx, "git", "config", "--global", "--get-all", key).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !ownGitHelperRE.MatchString(line) {
			return line
		}
	}
	return ""
}

func gitGlobalConfig(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", append([]string{"config", "--global"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git config --global %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

var shellSafeRE = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// gitCredentialHelper builds the credential.helper value. The leading "!"
// makes git run it through a shell, so the path is quoted for one.
func gitCredentialHelper() (string, error) {
	path, err := forgeExecutablePath()
	if err != nil {
		return "", fmt.Errorf("locating the forge executable: %w", err)
	}
	// Git runs helpers with sh on every platform, including Windows.
	path = filepath.ToSlash(path)
	if !shellSafeRE.MatchString(path) {
		path = "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	return "!" + path + " " + gitCredentialArgs, nil
}

// forgeExecutablePath prefers the forge found on PATH when it is this same
// binary. Package managers put a stable symlink there, whereas the resolved
// path of the running binary can include a version and break on upgrade.
func forgeExecutablePath() (string, error) {
	exe, err := forgeExecutable()
	if err != nil {
		return "", err
	}
	onPath, err := exec.LookPath(filepath.Base(exe))
	if err != nil {
		return exe, nil
	}
	onPath, err = filepath.Abs(onPath)
	if err != nil {
		return exe, nil
	}
	a, errA := os.Stat(exe)
	b, errB := os.Stat(onPath)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		return onPath, nil
	}
	return exe, nil
}

// offerGitSetup asks, after an interactive login, whether git should use the
// new credentials too. Problems are reported but never fail the login.
func offerGitSetup(ctx context.Context, reader *bufio.Reader, domain string) {
	domain = strings.ToLower(domain)
	if checkGitDomain(domain) != nil {
		return
	}
	if _, err := exec.LookPath("git"); err != nil {
		return
	}

	_, _ = fmt.Fprintf(os.Stderr, "Let git use these credentials for HTTPS remotes on %s? [Y/n] ", domain)
	line, _ := reader.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "", "y", "yes":
	default:
		_, _ = fmt.Fprintf(os.Stderr, "Left git unchanged. Run `forge auth setup-git --domain %s` to do this later.\n", domain)
		return
	}

	if _, err := setupGitDomain(ctx, domain, true); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Could not configure git: %v\n", err)
	}
}
