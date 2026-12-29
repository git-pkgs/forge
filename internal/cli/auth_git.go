package cli

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/spf13/cobra"
)

const (
	// gitHelperCommand is what 'forge auth setup-git' registers with Git. It
	// is looked up on PATH, so it keeps working after forge is upgraded or moved.
	gitHelperCommand = "!forge auth git-credential"

	// gitCredentialUsername is sent when the URL names no user. Forges accept
	// any non-empty name next to a token; this is the one GitHub documents.
	gitCredentialUsername = "x-access-token"
)

// gitCredential is what the credential helper answers a "get" request with.
type gitCredential struct {
	Username string
	Password string
}

func authGitCredentialCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "git-credential <get|store|erase>",
		Short: "Git credential helper backed by the tokens stored by forge",
		Long: `A Git credential helper. Run 'forge auth setup-git' to register it.

It answers 'get' for an HTTPS host only when the user config stores a token or
token-cmd for exactly that host. Tokens from environment variables are never
used, and 'store' and 'erase' do nothing, so Git never changes forge's config.`,
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "get":
			case "store", "erase":
				// Git sends the credential it wants stored or forgotten. Read it
				// so Git does not see a broken pipe, and ignore it.
				_, _ = io.Copy(io.Discard, cmd.InOrStdin())
				return nil
			default:
				return fmt.Errorf("unknown operation %q: use get, store or erase", args[0])
			}

			req := parseCredentialRequest(cmd.InOrStdin())
			cfg, err := config.Load()
			if err != nil || cfg == nil {
				return nil
			}
			cred, err := credentialFor(cfg, req)
			if err != nil {
				return err
			}
			if cred == nil {
				return nil
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "username=%s\npassword=%s\n", cred.Username, cred.Password)
			return err
		},
	}
}

// parseCredentialRequest reads Git's key=value lines up to the first blank line.
func parseCredentialRequest(r io.Reader) map[string]string {
	req := make(map[string]string)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			req[k] = v
		}
	}
	return req
}

// credentialFor returns the credential to answer a Git "get" request with, or
// nil when forge should stay silent so Git moves on to its next helper. The
// host comes only from Git's request, never from the current checkout, because
// Git also asks about submodules and other URLs. Only a token stored in the
// user config for that exact host is used, never an environment token such as
// FORGE_TOKEN, which applies to every host.
func credentialFor(cfg *config.Config, req map[string]string) (*gitCredential, error) {
	if req["protocol"] != "https" || req["host"] == "" {
		return nil, nil
	}
	host := strings.ToLower(req["host"])
	section, ok := cfg.Domains[host]
	if !ok || (section.Token == "" && section.TokenExec == "") {
		return nil, nil
	}

	token, err := section.ResolveToken(host)
	if err != nil {
		return nil, fmt.Errorf("the token command for %s failed", host)
	}
	// A line break or NUL in the token would let it add keys to the answer.
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return nil, nil
	}

	username := req["username"]
	if username == "" {
		username = gitCredentialUsername
	}
	return &gitCredential{Username: username, Password: token}, nil
}

var setupGitHostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

// setupGitHosts returns, sorted, the configured hosts that have a stored token
// or token-cmd and a name that is safe in a git config key.
func setupGitHosts(cfg *config.Config) []string {
	var hosts []string
	for name, section := range cfg.Domains {
		if (section.Token == "" && section.TokenExec == "") || !setupGitHostPattern.MatchString(name) {
			continue
		}
		hosts = append(hosts, name)
	}
	slices.Sort(hosts)
	return hosts
}

func authSetupGitCmd() *cobra.Command {
	var flagDomain string

	cmd := &cobra.Command{
		Use:   "setup-git",
		Short: "Let Git use the tokens stored by forge over HTTPS",
		Long: `Register forge as a Git credential helper for each host that has a token or
token-cmd in the user config, so 'git push' and 'forge pr create --push' need no
second login.

The helper is added to the global Git config for those hosts only
(credential.https://HOST.helper), after any helper already set, so how Git
authenticates elsewhere does not change. Running it again adds nothing new.`,
		Example: `  forge auth setup-git
  forge auth setup-git --domain github.com`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			if cfg == nil {
				cfg = &config.Config{}
			}

			hosts := setupGitHosts(cfg)
			if flagDomain != "" {
				want := strings.ToLower(flagDomain)
				if !slices.Contains(hosts, want) {
					return fmt.Errorf("no stored token for %q: run 'forge auth login --domain %s' first", flagDomain, flagDomain)
				}
				hosts = []string{want}
			}
			if len(hosts) == 0 {
				return fmt.Errorf("no stored tokens: run 'forge auth login' first")
			}

			for _, host := range hosts {
				key := "credential.https://" + host + ".helper"
				if slices.Contains(git.GlobalConfigValues(cmd.Context(), key), gitHelperCommand) {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: already set up\n", host)
					continue
				}
				if err := git.AddGlobalConfig(cmd.Context(), key, gitHelperCommand); err != nil {
					return fmt.Errorf("%s: %w", host, err)
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: git will use forge for HTTPS\n", host)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&flagDomain, "domain", "", "Set up only this host")
	return cmd
}
