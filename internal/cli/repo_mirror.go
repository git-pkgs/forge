package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/spf13/cobra"
)

type repoMirror struct {
	Source      string                 `json:"source"`
	Destination string                 `json:"destination"`
	Direction   forges.MirrorDirection `json:"direction"`
}

func repoMirrorCmd() *cobra.Command {
	var (
		flagFrom, flagTo, flagDirection string
		flagUsername, flagTokenCmd      string
		flagYes                         bool
	)
	cmd := &cobra.Command{
		Use:   "mirror --from <remote> --to <remote> --direction <push|pull>",
		Short: "Set up recurring mirroring between two remotes",
		Long: `Set up mirroring that a forge runs itself, between the repositories of two Git
remotes. With --direction push the source's forge pushes to the destination,
and with --direction pull the destination's forge fetches from the source.

GitLab can push, and pull with Premium or Ultimate, where a new pull mirror
replaces the project's existing one. Gitea, Forgejo and Arbinel can push. They
only create pull mirrors together with a new repository, which this command
doesn't do. Other forges have no API for setting up mirroring.

Mirroring can overwrite or delete branches and tags on the destination. --yes
skips the prompt that shows this.

The forge that runs the mirror stores the username and token it uses on the
other forge. --token-cmd takes a shell command that prints the token, so the
token itself stays out of the command line. A push always needs them, and a pull
only needs them if the source is private.`,
		Example: `  forge repo mirror --from codeberg --to github --direction push \
    --username octocat --token-cmd 'rbw get github-mirror-token'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagRepo != "" || flagHost != "" || flagRemote != "" || flagForgeType != "" {
				return fmt.Errorf("repo mirror takes --from and --to, not --repo (-R), --host, --remote or --forge-type")
			}
			if flagFrom == "" || flagTo == "" || flagDirection == "" {
				return fmt.Errorf("--from, --to and --direction are required")
			}
			direction := forges.MirrorDirection(flagDirection)
			if direction != forges.MirrorPush && direction != forges.MirrorPull {
				return fmt.Errorf("invalid --direction %q: must be push or pull", flagDirection)
			}
			if (flagUsername == "") != (flagTokenCmd == "") {
				return fmt.Errorf("--username and --token-cmd must be used together")
			}
			if direction == forges.MirrorPush && flagTokenCmd == "" {
				return fmt.Errorf("--username and --token-cmd are required to push to the destination")
			}

			from, fromErr := resolveRelease(flagFrom)
			to, toErr := resolveRelease(flagTo)
			if err := errors.Join(fromErr, toErr); err != nil {
				return err
			}
			result := repoMirror{Source: from.String(), Destination: to.String(), Direction: direction}
			if strings.EqualFold(result.Source, result.Destination) {
				return fmt.Errorf("remotes %q and %q point to the same repository", flagFrom, flagTo)
			}

			runner, other := from, to
			if direction == forges.MirrorPull {
				runner, other = to, from
			}
			mirrorer, ok := runner.forge.(forges.RepoMirrorer)
			if !ok || !slices.Contains(mirrorer.MirrorDirections(), direction) {
				return fmt.Errorf("%s: %w", runner.domain, notSupported(forges.ErrNotSupported, fmt.Sprintf("setting up a %s mirror", direction)))
			}

			r, err := other.forge.Repos().Get(cmd.Context(), other.owner, other.repo)
			if err != nil {
				return fmt.Errorf("getting repo %s: %w", other, err)
			}
			target, err := mirrorURL(r.CloneURL, apiBaseURL(other.forge, other.domain), flagTokenCmd != "")
			if err != nil {
				return fmt.Errorf("%s: %w", other, err)
			}

			if !flagYes {
				warning := "Branches and tags on the destination can be overwritten or deleted."
				if direction == forges.MirrorPull {
					warning += " A pull mirror it already has is replaced."
				}
				prompt := fmt.Sprintf("Source:      %s\nDestination: %s\nDirection:   %s, run by %s using %s\n%s Enable this mirror? [y/N] ",
					result.Source, result.Destination, direction, runner.domain, target, warning)
				if err := confirm(output.Sanitize(prompt)); err != nil {
					return err
				}
			}

			opts := forges.CreateMirrorOpts{Direction: direction, URL: target, Username: flagUsername}
			if flagTokenCmd != "" {
				opts.Password, err = config.DomainSection{TokenExec: flagTokenCmd}.ResolveToken(other.domain)
				if err != nil {
					return fmt.Errorf("token command failed: %w", err)
				}
				if opts.Password == "" {
					return fmt.Errorf("token command printed nothing")
				}
			}
			if err := mirrorer.CreateMirror(cmd.Context(), runner.owner, runner.repo, opts); err != nil {
				return fmt.Errorf("creating %s mirror on %s: %w", direction, runner, redactError(err, opts.Password))
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(result)
			}
			_, _ = fmt.Fprintf(os.Stdout, "Created %s mirror %s -> %s\n", direction, output.Sanitize(result.Source), output.Sanitize(result.Destination))
			return nil
		},
	}
	cmd.Flags().StringVar(&flagFrom, "from", "", "Git remote of the source repository")
	cmd.Flags().StringVar(&flagTo, "to", "", "Git remote of the destination repository")
	cmd.Flags().StringVar(&flagDirection, "direction", "", "push (run by the source's forge) or pull (run by the destination's forge)")
	cmd.Flags().StringVar(&flagUsername, "username", "", "Username the mirror uses on the other forge")
	cmd.Flags().StringVar(&flagTokenCmd, "token-cmd", "", "Shell command whose stdout is the token the mirror uses on the other forge")
	cmd.Flags().BoolVarP(&flagYes, "yes", "y", false, "Skip confirmation")
	_ = cmd.RegisterFlagCompletionFunc("from", completeRemoteNames)
	_ = cmd.RegisterFlagCompletionFunc("to", completeRemoteNames)
	_ = cmd.RegisterFlagCompletionFunc("direction", cobra.FixedCompletions([]string{"push", "pull"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// mirrorURL returns cloneURL without credentials. It refuses plain HTTP if a
// token would be sent to a forge that is otherwise reached over HTTPS.
func mirrorURL(cloneURL, apiURL string, withToken bool) (string, error) {
	u, err := url.Parse(cloneURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("no HTTP(S) clone URL available")
	}
	if withToken && u.Scheme == "http" && !strings.HasPrefix(apiURL, "http://") {
		return "", errors.New("refusing to use the token with its plain HTTP clone URL")
	}
	u.User = nil
	return u.String(), nil
}

// redactError hides secret in err's message, in case the server repeats the
// request in its response.
func redactError(err error, secret string) error {
	if secret == "" {
		return err
	}
	msg := err.Error()
	for _, s := range []string{secret, strings.TrimPrefix(url.UserPassword("", secret).String(), ":")} {
		quoted, _ := json.Marshal(s)
		msg = strings.NewReplacer(s, "*****", strings.Trim(string(quoted), `"`), "*****").Replace(msg)
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}
