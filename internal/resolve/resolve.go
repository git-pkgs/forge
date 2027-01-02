package resolve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/arbinel"
	"github.com/git-pkgs/forge/factory"
	"github.com/git-pkgs/forge/gerrit"
	"github.com/git-pkgs/forge/gitea"
	ghforge "github.com/git-pkgs/forge/github"
	glforge "github.com/git-pkgs/forge/gitlab"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/radicle"
	"github.com/git-pkgs/forge/tangled"
)

const defaultRemote = "origin"

var (
	remoteName = defaultRemote
	// remoteChosen is false while remoteName is the built-in default.
	remoteChosen      bool
	hostOverride      string
	schemeOverride    string
	forgeTypeOverride string

	// testForge allows tests to inject a mock forge. When set, Repo() returns
	// this forge directly without network or git resolution.
	testForge  forges.Forge
	testOwner  string
	testRepo   string
	testDomain string
)

// SetRemote sets which git remote to read when resolving the current
// repository. The CLI calls this from the --remote persistent flag.
// An empty string is ignored so callers can pass the flag value
// unconditionally.
func SetRemote(name string) {
	if name != "" {
		remoteName = name
		remoteChosen = true
	}
}

// UseDefaultRemote selects origin without counting it as the user's choice,
// so a missing origin can fall back to a rad:// "rad" remote.
func UseDefaultRemote() {
	remoteName = defaultRemote
	remoteChosen = false
}

// RemoteName returns the name of the git remote being used for resolution.
// This is "origin" by default, or whatever was set via SetRemote.
func RemoteName() string {
	return remoteName
}

// SetHost forces a specific forge domain, taking precedence over FORGE_HOST,
// --forge-type, and git remote detection. The CLI calls this from the --host
// persistent flag. An empty string is ignored. A leading http:// or https://
// is stripped from the stored host and remembered as the API scheme for that
// host so plain-HTTP self-hosted instances can be addressed.
func SetHost(host string) {
	if host == "" {
		return
	}
	schemeOverride, hostOverride = splitScheme(host)
}

// splitScheme splits a leading http:// or https:// off s and returns
// (scheme, host). If s has no scheme, scheme is "".
func splitScheme(s string) (scheme, host string) {
	s = strings.TrimRight(s, "/")
	u, err := url.Parse(s)
	if err == nil && u.Host != "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			return "http", u.Host
		case "https":
			return "https", u.Host
		}
	}
	return "", s
}

// SetForgeType forces the API client implementation for the resolved domain,
// skipping config lookup and network probing. The CLI calls this from the
// --forge-type persistent flag. An empty string is ignored.
func SetForgeType(forgeType string) {
	if forgeType != "" {
		forgeTypeOverride = forgeType
	}
}

// SetTestForge configures a mock forge for testing. Repo() returns it directly;
// ForgeForDomain() returns it when the requested domain matches the test domain.
func SetTestForge(forge forges.Forge, owner, repo, domain string) {
	testForge = forge
	testOwner = owner
	testRepo = repo
	testDomain = domain
}

// ResetTestForge clears the test forge configuration.
func ResetTestForge() {
	testForge = nil
	testOwner = ""
	testRepo = ""
	testDomain = ""
}

// Repo figures out the forge, owner, and repo name from flags or a git remote.
// The --repo (-R) flag takes precedence; otherwise it parses the remote selected
// by --remote, config, or the "origin" fallback.
func Repo(flagRepo, flagForgeType string) (forge forges.Forge, owner, repo, domain string, err error) {
	if testForge != nil {
		return testForge, testOwner, testRepo, testDomain, nil
	}
	if flagRepo != "" {
		return repoFromFlag(flagRepo, flagForgeType)
	}
	return repoFromGitRemote(flagForgeType)
}

func repoFromFlag(flagRepo, flagForgeType string) (forges.Forge, string, string, string, error) {
	if host, hasHost, rid, ok := splitRadicleRepo(flagRepo); ok {
		return radicleRepo(host, hasHost, rid, flagForgeType)
	}

	parts := strings.Split(flagRepo, "/")

	var domain, owner, repo string
	switch len(parts) {
	case 2:
		// owner/repo
		owner, repo = parts[0], parts[1]
		domain = Domain(flagForgeType)
		if domain == "" {
			return nil, "", "", "", fmt.Errorf("domain is required for this forge type")
		}
	case 3:
		// host/owner/repo
		domain, owner, repo = mapSSHHost(parts[0]), parts[1], parts[2]
	default:
		return nil, "", "", "", fmt.Errorf("invalid repo format %q, expected OWNER/REPO or HOST/OWNER/REPO", flagRepo)
	}

	client := newClient(domain)
	f, err := forgeForDomainMaybeConfig(context.Background(), client, domain)
	if err != nil {
		return nil, "", "", "", err
	}
	return f, owner, repo, domain, nil
}

// hasHost is true whenever a host part was given, even an empty one, so that
// "/rad:<RID>" is rejected rather than treated as a bare ID.
func splitRadicleRepo(flagRepo string) (host string, hasHost bool, rid string, ok bool) {
	i := strings.LastIndex(flagRepo, "/")
	rid = flagRepo[i+1:]
	if !strings.HasPrefix(rid, radicle.RIDPrefix) {
		return "", false, "", false
	}
	if i >= 0 {
		return flagRepo[:i], true, rid, true
	}
	return "", false, rid, true
}

// There is deliberately no default node, so a RID never goes to a seed the user did not choose.
func radicleRepo(host string, hasHost bool, rid, flagForgeType string) (forges.Forge, string, string, string, error) {
	ft := flagForgeType
	if ft == "" {
		ft = forgeTypeOverride
	}
	if ft != "" && ft != string(forges.Radicle) {
		return nil, "", "", "", fmt.Errorf("repository %q is a Radicle ID but --forge-type is %q", rid, ft)
	}
	if rid == radicle.RIDPrefix {
		return nil, "", "", "", fmt.Errorf("invalid repo format %q: missing Radicle repository ID", rid)
	}

	var scheme, domain string
	if hasHost {
		rest := host
		if _, after, found := strings.Cut(host, "://"); found {
			rest = after
		}
		scheme, domain = splitScheme(host)
		if rest == "" || strings.ContainsAny(rest, "/?#@") || (scheme == "" && rest != host) {
			return nil, "", "", "", fmt.Errorf("invalid repo format %q, expected rad:<RID> or HOST/rad:<RID>", host+"/"+rid)
		}
	} else {
		var err error
		domain, err = radicleDomain()
		if err != nil {
			return nil, "", "", "", err
		}
		// --host, FORGE_HOST and config section names reach here unchecked,
		// so apply the same rule as HOST/rad:<RID>: a bare host[:port] only.
		if domain == "" || strings.ContainsAny(domain, "/?#@") {
			return nil, "", "", "", fmt.Errorf("invalid Radicle node %q, expected HOST or HOST:PORT", domain)
		}
	}

	baseURL := baseURLFor(domain)
	if scheme != "" {
		baseURL = scheme + "://" + domain
	}
	// No token: the backend never sends one, and looking it up could run a
	// token-cmd or pick up FORGE_TOKEN for no reason.
	f := radicle.New(baseURL, "", HTTPClient())
	return f, "", rid, domain, nil
}

// radicleDomain picks the Radicle node for a rad:<RID> given without a host.
// Config sections only count when the user config declares type = radicle.
func radicleDomain() (string, error) {
	if hostOverride != "" {
		return hostOverride, nil
	}
	if _, d := splitScheme(os.Getenv("FORGE_HOST")); d != "" {
		return d, nil
	}

	var nodes []string
	if cfg, err := config.Load(); err == nil && cfg != nil {
		for name, ds := range cfg.Domains {
			// Only the user's own config may pick the node. A project .forge
			// file comes with the repository, so trusting it would let a
			// cloned repo send the RID and any FORGE_TOKEN to its own host.
			if ds.UserType == string(forges.Radicle) {
				nodes = append(nodes, name)
			}
		}
	}
	switch len(nodes) {
	case 1:
		return nodes[0], nil
	case 0:
		return "", fmt.Errorf("no Radicle node configured: pass --host (for example --host seed.radicle.dev), use -R HOST/rad:<RID> or add a section with type = radicle to your user config")
	default:
		sort.Strings(nodes)
		return "", fmt.Errorf("several Radicle nodes are configured (%s): pick one with --host or -R HOST/rad:<RID>", strings.Join(nodes, ", "))
	}
}

func repoFromGitRemote(flagForgeType string) (forges.Forge, string, string, string, error) {
	name, rawURL, err := remoteURL()
	if err != nil {
		return nil, "", "", "", err
	}
	return repoFromRemoteURL(name, rawURL, flagForgeType)
}

// ErrLocalRemote reports a git remote that is a local path, with no forge behind it.
var ErrLocalRemote = errors.New("local path has no forge")

// RepoForRemote resolves a named fetch remote without changing the selected remote.
// It returns ErrLocalRemote when the remote is a local path.
func RepoForRemote(name, flagForgeType string) (forges.Forge, string, string, string, error) {
	rawURL, err := gitRemoteURL(name)
	if err != nil {
		return nil, "", "", "", remoteReadError(name, err)
	}
	if isLocalPath(rawURL) {
		return nil, "", "", "", ErrLocalRemote
	}
	return repoFromRemoteURL(name, rawURL, flagForgeType)
}

func repoFromRemoteURL(name, rawURL, flagForgeType string) (forges.Forge, string, string, string, error) {
	if strings.HasPrefix(rawURL, radicle.RemoteScheme) {
		rid, err := radicle.ParseRemoteURL(rawURL)
		if err != nil {
			return nil, "", "", "", fmt.Errorf("parsing remote %q URL: %w", name, err)
		}
		return radicleRepo("", false, rid, flagForgeType)
	}
	domain, owner, repo, err := parseRemoteURL(name, rawURL)
	if err != nil {
		return nil, "", "", "", err
	}
	// --host picks the forge to talk to; the remote still supplies owner/repo,
	// e.g. for a repo mirrored from a self-hosted forge to github.com.
	if hostOverride != "" {
		domain = hostOverride
	}

	client := newClient(domain)
	f, err := forgeForDomainMaybeConfig(context.Background(), client, domain)
	if err != nil {
		return nil, "", "", "", err
	}
	return f, owner, repo, domain, nil
}

// ResourceFromURL resolves a forge and resource details from a full forge URL.
func ResourceFromURL(rawURL string) (forge forges.Forge, domain string, ref *forges.ResourceRef, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", nil, fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme == "" {
		u, err = url.Parse("https://" + rawURL)
		if err != nil {
			return nil, "", nil, fmt.Errorf("invalid URL: %w", err)
		}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, "", nil, fmt.Errorf("invalid URL scheme %q: must be http or https", u.Scheme)
	}
	if u.Host == "" {
		return nil, "", nil, fmt.Errorf("invalid URL: host is required")
	}

	domain = u.Host
	path := strings.Trim(u.Path, "/")
	baseURL := scheme + "://" + domain

	var f forges.Forge
	if testForge != nil {
		f = testForge
	} else {
		client := newClientForBaseURL(domain, baseURL)
		f, err = forgeForDomainAtBaseURL(context.Background(), client, domain, baseURL)
		if err != nil {
			return nil, "", nil, err
		}
	}

	parts := strings.Split(path, "/")
	ref, err = f.ParsePath(parts)
	if err != nil {
		return nil, "", nil, err
	}

	return f, domain, ref, nil
}

// resolveRemote reads only the selected remote, without the rad fallback,
// since its callers need a host and a Radicle remote has none.
func resolveRemote() (domain, owner, repo string, err error) {
	rawURL, err := gitRemoteURL(remoteName)
	if err != nil {
		return "", "", "", remoteReadError(remoteName, err)
	}
	return parseRemoteURL(remoteName, rawURL)
}

// radicleRemoteName is the remote rad clone and rad init create in place of origin.
const radicleRemoteName = "rad"

// remoteURL returns the selected remote's name and URL. When no remote was
// chosen and origin is missing, it falls back to a rad:// "rad" remote.
func remoteURL() (name, rawURL string, err error) {
	rawURL, err = gitRemoteURL(remoteName)
	if err == nil {
		return remoteName, rawURL, nil
	}
	if !remoteChosen && remoteName == defaultRemote {
		if radURL, radErr := gitRemoteURL(radicleRemoteName); radErr == nil && strings.HasPrefix(radURL, radicle.RemoteScheme) {
			return radicleRemoteName, radURL, nil
		}
	}
	return "", "", remoteReadError(remoteName, err)
}

// SelectedRemoteName returns the name of the git remote selected by the current
// remote settings and fallback rules, using the same selection as remoteURL.
func SelectedRemoteName() (string, error) {
	name, _, err := remoteURL()
	if err != nil {
		return "", err
	}
	return name, nil
}

func remoteReadError(name string, err error) error {
	return fmt.Errorf("reading remote %q (not in a git repo, or remote not configured; use -R or --remote): %w", name, err)
}

func parseRemoteURL(name, rawURL string) (domain, owner, repo string, err error) {
	if strings.HasPrefix(rawURL, radicle.RemoteScheme) {
		return "", "", "", fmt.Errorf("remote %q is a Radicle remote and has no host", name)
	}
	domain, owner, repo, err = ParseRemoteURL(rawURL)
	if err != nil {
		return "", "", "", fmt.Errorf("parsing remote %q URL: %w", name, err)
	}
	return domain, owner, repo, nil
}

// mapSSHHost translates a git-over-ssh hostname to the corresponding API
// hostname when the config declares them as different. Self-hosted GitLab
// can serve ssh on ssh.gitlab.test while the API lives at gitlab.test;
// without this mapping the parsed remote domain would point at the wrong host.
// A configured ssh_host takes precedence over factory.DefaultHostAliases.
// Returns the input unchanged when neither maps it.
func mapSSHHost(domain string) string {
	cfg, err := config.Load()
	if err == nil {
		if api := cfg.DomainForSSHHost(domain); api != "" {
			return api
		}
	}
	if api, ok := factory.DefaultHostAliases()[strings.ToLower(domain)]; ok {
		return api
	}
	return domain
}

func gitRemoteURL(name string) (string, error) {
	out, err := exec.Command("git", "remote", "get-url", "--", name).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// PushRemoteRepo returns the forge domain, owner, and repository addressed by
// a remote's push URL. Git falls back to the fetch URL when no push URL is set.
func PushRemoteRepo(ctx context.Context, name string) (domain, owner, repo string, err error) {
	out, err := exec.CommandContext(ctx, "git", "remote", "get-url", "--push", name).Output()
	if err != nil {
		return "", "", "", err
	}

	rawURL := strings.TrimSpace(string(out))
	if isLocalPath(rawURL) {
		return "", "", "", fmt.Errorf("push remote %q uses a local path", name)
	}

	return ParseRemoteURL(rawURL)
}

// isLocalPath follows git's rule: without a colon before the first slash, a
// remote is a path, which may be relative.
func isLocalPath(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	host, _, _ := strings.Cut(rawURL, "/")
	return filepath.IsAbs(rawURL) || !strings.Contains(host, ":") || (err == nil && parsed.Scheme == "file")
}

// ParseRemoteURL returns the forge domain, owner, and repository a git remote
// URL addresses, with a configured ssh_host mapped to its API domain.
func ParseRemoteURL(rawURL string) (domain, owner, repo string, err error) {
	domain, owner, repo, err = forges.ParseRepoURL(rawURL)
	if err != nil {
		return "", "", "", err
	}
	return mapSSHHost(domain), owner, repo, nil
}

// FetchRemoteRepo returns the forge domain, owner, and repository a remote
// fetches from, ignoring any separate push URL.
func FetchRemoteRepo(name string) (domain, owner, repo string, err error) {
	rawURL, err := gitRemoteURL(name)
	if err != nil {
		return "", "", "", remoteReadError(name, err)
	}
	if isLocalPath(rawURL) {
		return "", "", "", fmt.Errorf("remote %q uses a local path", name)
	}
	return parseRemoteURL(name, rawURL)
}

// OwnerForBranch returns the repository owner for the remote that the given
// branch tracks. This is useful for determining which fork a branch was pushed
// to when creating pull requests.
func OwnerForBranch(ctx context.Context, branch string) (string, error) {
	remoteKey := fmt.Sprintf("branch.%s.remote", branch)
	out, err := exec.CommandContext(ctx, "git", "config", "--get", remoteKey).Output()
	if err != nil {
		return "", err
	}
	remote := strings.TrimSpace(string(out))
	if remote == "" {
		return "", fmt.Errorf("no remote configured")
	}

	remoteURL, err := gitRemoteURL(remote)
	if err != nil {
		return "", err
	}

	_, owner, _, err := forges.ParseRepoURL(remoteURL)
	if err != nil {
		return "", err
	}
	return owner, nil
}

func newClient(domain string) *forges.Client {
	return newClientForBaseURL(domain, baseURLFor(domain))
}

func newClientForBaseURL(domain, baseURL string) *forges.Client {
	token := TokenForDomain(domain)
	var opts []forges.Option
	if token != "" {
		opts = append(opts, forges.WithToken(domain, token))
	}

	// Share one client for detection and every backend, so forges found by
	// probing get the same User-Agent, redirect policy and read-only mode as the
	// defaults.
	hc := HTTPClient()
	opts = append(opts, forges.WithHTTPClient(hc))

	// Register default forges first, so config-based registrations override them.
	// Only domain's forge is used, so the others get no token. Looking theirs up
	// could run their token commands.
	defaultToken := func(d string) string {
		if strings.EqualFold(d, domain) {
			return token
		}
		return ""
	}
	for d, f := range factory.DefaultForges(defaultToken, hc) {
		opts = append(opts, forges.WithForge(d, f))
	}

	// If --forge-type was given or the config knows this domain's type,
	// register it after defaults so it takes precedence and probing is skipped.
	ft := forgeTypeOverride
	if ft == "" {
		ft = configForgeType(domain)
	}
	if f := forgeForType(ft, baseURL, token, hc); f != nil {
		opts = append(opts, forges.WithForge(domain, f))
	}

	return forges.NewClient(opts...)
}

// baseURLFor returns the API base URL for a domain. The scheme is chosen from,
// in order: a scheme given via --host, a scheme in FORGE_HOST (when it names
// this domain), the config [domain] scheme key, then https.
func baseURLFor(domain string) string {
	if schemeOverride != "" && hostOverride == domain {
		return schemeOverride + "://" + domain
	}
	if s, h := splitScheme(os.Getenv("FORGE_HOST")); s != "" && h == domain {
		return s + "://" + domain
	}
	if s := configScheme(domain); s != "" {
		return s + "://" + domain
	}
	return "https://" + domain
}

func forgeForType(forgeType, baseURL, token string, hc *http.Client) forges.Forge {
	switch forgeType {
	case "gitea", "forgejo":
		return gitea.New(baseURL, token, hc)
	case "arbinel":
		return arbinel.New(baseURL, token, hc)
	case "gitlab":
		return glforge.New(baseURL, token, hc)
	case "github":
		return ghforge.NewWithBase(baseURL, token, hc)
	case "gerrit":
		return gerrit.New(baseURL, token, hc)
	case "tangled":
		return tangled.New(baseURL, token, hc)
	case "radicle":
		return radicle.New(baseURL, token, hc)
	}
	return nil
}

// forgeForDomainMaybeConfig tries the client's registered forges first. If that
// fails and the config declares a type for the domain, it registers the domain
// using that type (skipping network detection). Otherwise falls back to probing.
func forgeForDomainMaybeConfig(ctx context.Context, client *forges.Client, domain string) (forges.Forge, error) {
	return forgeForDomainAtBaseURL(ctx, client, domain, baseURLFor(domain))
}

func forgeForDomainAtBaseURL(ctx context.Context, client *forges.Client, domain, baseURL string) (forges.Forge, error) {
	f, err := client.ForgeFor(domain)
	if err == nil {
		return f, nil
	}
	token := TokenForDomain(domain)
	if regErr := client.RegisterDomain(ctx, baseURL, token, factory.Builders()); regErr != nil {
		return nil, fmt.Errorf("unknown forge at %s: %w (use --forge-type, or set type under [%s] in config, to skip detection)", domain, regErr, domain)
	}
	return client.ForgeFor(domain)
}

// configForgeType returns the forge type for a domain from config files,
// or empty string if not configured.
func configForgeType(domain string) string {
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.Domains[strings.ToLower(domain)].Type
}

// configScheme returns the API scheme for a domain from config files,
// or empty string if not configured.
func configScheme(domain string) string {
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.Domains[strings.ToLower(domain)].Scheme
}

// TokenForDomain looks up an auth token. Checks environment variables first
// (highest precedence), then falls back to the user config file.
func TokenForDomain(domain string) string {
	if t := TokenForDomainEnv(domain); t != "" {
		return t
	}

	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return ""
	}
	token, err := cfg.Domains[strings.ToLower(domain)].ResolveToken(domain)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forge: token command for %s failed: %v\n", domain, err)
	}
	return token
}

// TokenForDomainEnv looks up a token from environment variables only.
// Checks domain-specific variables first, then falls back to FORGE_TOKEN.
func TokenForDomainEnv(domain string) string {
	switch strings.ToLower(domain) {
	case "github.com":
		if t := os.Getenv("GITHUB_TOKEN"); t != "" {
			return t
		}
		if t := os.Getenv("GH_TOKEN"); t != "" {
			return t
		}
	case "gitlab.com":
		if t := os.Getenv("GITLAB_TOKEN"); t != "" {
			return t
		}
		if t := os.Getenv("GLAB_TOKEN"); t != "" {
			return t
		}
	case "codeberg.org":
		if t := os.Getenv("FORGEJO_TOKEN"); t != "" {
			return t
		}
		if t := os.Getenv("GITEA_TOKEN"); t != "" {
			return t
		}
	case "codefloe.com":
		if t := os.Getenv("CODEFLOE_TOKEN"); t != "" {
			return t
		}
	case "bitbucket.org":
		if t := os.Getenv("BITBUCKET_TOKEN"); t != "" {
			return t
		}
	case "tangled.org":
		if t := os.Getenv("TANGLED_TOKEN"); t != "" {
			return t
		}
	case "upstream.codes":
		if t := os.Getenv("UPSTREAM_TOKEN"); t != "" {
			return t
		}
	}

	// FORGE_TOKEN is a fallback for any domain without a specific token.
	return os.Getenv("FORGE_TOKEN")
}

// ForgeForDomain returns a Forge instance for the given domain.
// If the domain isn't a known forge, it checks config then probes the server.
func ForgeForDomain(domain string) (forges.Forge, error) {
	if testForge != nil && (testDomain == "" || testDomain == domain) {
		return testForge, nil
	}
	if domain == "" {
		return nil, fmt.Errorf("domain is required")
	}
	client := newClient(domain)
	return forgeForDomainMaybeConfig(context.Background(), client, domain)
}

// Domain decides which forge host to talk to when the user supplies a bare
// owner or owner/repo argument. Precedence: --host flag, FORGE_HOST env,
// explicit --forge-type, the current directory's git remote, the config
// default forge type, then github.com.
func Domain(forgeType string) string {
	if hostOverride != "" {
		return hostOverride
	}
	if _, d := splitScheme(os.Getenv("FORGE_HOST")); d != "" {
		return d
	}
	if forgeType != "" {
		return defaultDomainForType(forgeType)
	}
	if d, _, _, err := resolveRemote(); err == nil {
		return d
	}
	if cfg, err := config.Load(); err == nil && cfg != nil && cfg.Default.ForgeType != "" {
		return defaultDomainForType(cfg.Default.ForgeType)
	}
	return "github.com"
}

func defaultDomainForType(forgeType string) string {
	switch forgeType {
	case "gitlab":
		return "gitlab.com"
	case "gitea", "forgejo":
		return "codeberg.org"
	case "arbinel":
		return "codefloe.com"
	case "bitbucket":
		return "bitbucket.org"
	case "gerrit":
		return ""
	case "tangled":
		return "tangled.org"
	case "radicle":
		// Radicle has no canonical host, and silently picking a public seed
		// would leak which repositories the user looks at.
		return ""
	default:
		return "github.com"
	}
}
