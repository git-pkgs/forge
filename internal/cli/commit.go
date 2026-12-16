package cli

import (
	"fmt"
	"os"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

var commitCmd = &cobra.Command{
	Use:   "commit",
	Short: "View commits (Arbinel only)",
}

func init() {
	rootCmd.AddCommand(commitCmd)
	commitCmd.AddCommand(commitChangeIDCmd())
}

func commitChangeIDCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "change-id <ref>",
		Short: "Print the Jujutsu change ID of a commit",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}
			provider, ok := forge.(forges.ChangeIDProvider)
			if !ok {
				return notSupported(forges.ErrNotSupported, "commit change IDs")
			}
			id, err := provider.GetChangeID(cmd.Context(), owner, repoName, args[0])
			if err != nil {
				return err
			}
			if id == "" {
				return fmt.Errorf("commit %s has no change ID", args[0])
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(map[string]string{"change_id": id})
			}
			_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(id))
			return nil
		},
	}
}
