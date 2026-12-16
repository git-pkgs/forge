package cli

import (
	"fmt"
	"os"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

var pagesCmd = &cobra.Command{
	Use:   "pages",
	Short: "View a repository's Pages site (Arbinel only)",
}

func init() {
	rootCmd.AddCommand(pagesCmd)
	pagesCmd.AddCommand(pagesStatusCmd())
	pagesCmd.AddCommand(pagesLogCmd())
}

func pagesProvider() (p forges.PagesProvider, owner, repo string, err error) {
	forge, owner, repo, _, err := resolve.Repo(flagRepo, flagForgeType)
	if err != nil {
		return nil, "", "", err
	}
	p, ok := forge.(forges.PagesProvider)
	if !ok {
		return nil, "", "", notSupported(forges.ErrNotSupported, "Pages")
	}
	return p, owner, repo, nil
}

func pagesStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the state of the latest Pages build",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			pages, owner, repoName, err := pagesProvider()
			if err != nil {
				return err
			}
			status, err := pages.GetPagesStatus(cmd.Context(), owner, repoName)
			if err != nil {
				return fmt.Errorf("getting Pages status: %w", err)
			}

			p := printer()
			switch p.Format {
			case output.JSON:
				return p.PrintJSON(status)
			case output.Plain:
				p.PrintPlain([]string{output.Sanitize(status.Build)})
				return nil
			}

			_, _ = fmt.Fprintf(os.Stdout, "Build:       %s\n", output.Sanitize(status.Build))
			if status.DeployKeyRequired {
				key := "missing"
				if status.DeployKeyPresent {
					key = "present"
				}
				_, _ = fmt.Fprintf(os.Stdout, "Deploy key:  %s\n", key)
			}
			return nil
		},
	}
}

func pagesLogCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "log",
		Short: "Show the latest Pages build log",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			pages, owner, repoName, err := pagesProvider()
			if err != nil {
				return err
			}
			log, err := pages.GetPagesLog(cmd.Context(), owner, repoName)
			if err != nil {
				return fmt.Errorf("getting Pages log: %w", err)
			}
			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(map[string]string{"log": log})
			}
			_, err = fmt.Fprint(os.Stdout, log)
			return err
		},
	}
}
