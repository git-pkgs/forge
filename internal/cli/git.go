package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"

	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

// errReadOnlyGit explains why "forge git" does nothing in read-only mode:
// forge can't tell which git commands write, so it hands git no token at all.
var errReadOnlyGit = errors.New("forge git is not available in read-only mode, because forge can't limit git to reads; run git directly to use its own credentials")

func init() {
	rootCmd.AddCommand(gitCmd())
}

func gitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "git [<git arguments>...]",
		Short: "Run git with forge's credentials",
		Long: `Run git with the given arguments, authenticating HTTPS remotes with the
tokens stored by "forge auth login".

Everything after "git" is passed to git untouched and git's exit status is
returned, so this does exactly what the same git command would, except that
git asks forge for credentials. That applies to this one run only: nothing is
written to git's config. To make plain "git" behave this way permanently, use
"forge auth setup-git".

By default forge answers for every host it has a token for, and only ever
gives a token to the host it belongs to. Put --host before "git" to answer
for that host alone, which also lets FORGE_TOKEN be used for it. Other forge
flags, such as --remote and --repo, have no effect here: git decides which
remote and host it talks to. In read-only mode (--read-only or
FORGE_READ_ONLY) forge gives git no token and this command refuses to run.`,
		Example: `  forge git push -u origin main
  forge git clone https://gitea.example.com/me/project.git
  forge --host gitea.example.com git fetch --all`,
		// Git's own flags must reach git, so forge parses none after "git".
		DisableFlagParsing: true,
		// Git has already reported its own failure.
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var env []string
			err := errReadOnlyGit
			if !resolve.ReadOnly() {
				env, err = userGitEnv(os.Environ(), flagHost)
			}
			if err != nil {
				_, _ = fmt.Fprintln(os.Stderr, "Error:", err)
				return err
			}

			c := exec.CommandContext(cmd.Context(), "git", args...)
			c.Env = env
			c.Stdin = os.Stdin
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr

			// Ctrl+C reaches git directly through the terminal. Forge
			// must outlive it to pass on its exit status.
			signal.Ignore(os.Interrupt)
			defer signal.Reset(os.Interrupt)

			err = c.Run()
			var exitErr *exec.ExitError
			switch {
			case err == nil:
				return nil
			case errors.As(err, &exitErr):
				code := exitErr.ExitCode()
				if code < 0 {
					code = 1 // killed by a signal
				}
				return &exitError{code: code, msg: fmt.Sprintf("git exited with status %d", code)}
			default:
				_, _ = fmt.Fprintln(os.Stderr, "Error: running git:", err)
				return err
			}
		},
	}
}

// userGitEnv builds the environment for "forge git". With no host, git may
// use forge's credentials for every authenticated host. With one, only for
// that host, and FORGE_HOST is set so the helper offers FORGE_TOKEN to it.
func userGitEnv(base []string, host string) ([]string, error) {
	if host == "" {
		return gitCredentialEnv(base, authenticatedGitDomains()), nil
	}

	domain := strings.ToLower(hostOnly(host))
	// The helper runs as a child of git, so it learns of --host through
	// the environment. Set it first: it decides whether FORGE_TOKEN counts.
	restore := setEnvTemporarily("FORGE_HOST", host)
	err := checkGitDomain(domain)
	restore()
	if err != nil {
		return nil, err
	}
	return gitCredentialEnv(append(base, "FORGE_HOST="+host), []string{domain}), nil
}

func setEnvTemporarily(key, value string) (restore func()) {
	old, had := os.LookupEnv(key)
	_ = os.Setenv(key, value)
	return func() {
		if had {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	}
}
