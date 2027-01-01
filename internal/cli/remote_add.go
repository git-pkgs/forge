package cli

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

type remoteAddResult struct {
	Remote string `json:"remote"`
	URL    string `json:"url"`
	Added  bool   `json:"added"`
}

func remoteAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <name> <OWNER/REPO>",
		Short: "Add a Git remote for a repository",
		Long: `Resolve a repository's clone URL using the same SSH or HTTPS preference as
'forge repo clone' and add it as a Git remote. If the remote already exists and
points to a different repository, report the conflict without modifying it.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, repoArg := args[0], args[1]
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("remote name cannot be empty")
			}

			ctx := cmd.Context()
			remotes, err := git.Remotes(ctx, "")
			if err != nil {
				return err
			}

			exists := slices.Contains(remotes, name)
			var existingURL string
			if exists {
				out, err := exec.CommandContext(ctx, "git", "remote", "get-url", "--", name).Output()
				if err != nil {
					return fmt.Errorf("reading remote %q URL: %w", name, err)
				}
				existingURL = strings.TrimSpace(string(out))
			}

			f, owner, repoName, domain, err := resolve.Repo(repoArg, flagForgeType)
			if err != nil {
				return err
			}
			r, err := f.Repos().Get(ctx, owner, repoName)
			if err != nil {
				return fmt.Errorf("getting repo %s: %w", repoDisplayName(owner, repoName), err)
			}

			url := cloneURL(domain, r.CloneURL, r.SSHURL)
			if url == "" && r.HTMLURL != "" {
				url = r.HTMLURL + ".git"
			}
			if url == "" {
				return fmt.Errorf("no clone URL available for %s", repoDisplayName(owner, repoName))
			}

			if exists {
				if remoteMatches(existingURL, url) {
					return printRemoteAdd(remoteAddResult{Remote: name, URL: existingURL, Added: false})
				}
				return fmt.Errorf("remote %q already exists and points to %s", name, existingURL)
			}

			addCmd := exec.CommandContext(ctx, "git", "remote", "add", "--", name, url)
			var stderr strings.Builder
			addCmd.Stderr = &stderr
			if err := addCmd.Run(); err != nil {
				if msg := strings.TrimSpace(stderr.String()); msg != "" {
					return fmt.Errorf("adding remote %q: %w: %s", name, err, msg)
				}
				return fmt.Errorf("adding remote %q: %w", name, err)
			}
			return printRemoteAdd(remoteAddResult{Remote: name, URL: url, Added: true})
		},
	}
}

func printRemoteAdd(res remoteAddResult) error {
	p := printer()
	if p.Format == output.JSON {
		return p.PrintJSON(res)
	}
	if p.Format == output.Plain {
		p.PrintPlain([]string{output.Sanitize(res.Remote) + "\t" + output.Sanitize(res.URL)})
		return nil
	}
	if res.Added {
		_, _ = fmt.Fprintf(os.Stdout, "Added remote %s -> %s\n", output.Sanitize(res.Remote), output.Sanitize(res.URL))
	} else {
		_, _ = fmt.Fprintf(os.Stdout, "Remote %s already points to %s\n", output.Sanitize(res.Remote), output.Sanitize(res.URL))
	}
	return nil
}
