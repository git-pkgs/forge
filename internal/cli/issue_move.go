package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

func issueMoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "move <number> <owner/repo>",
		Short: "Move an issue to another repository (Arbinel only)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}
			targetOwner, targetRepo, ok := strings.Cut(args[1], "/")
			if !ok || targetOwner == "" || targetRepo == "" || strings.Contains(targetRepo, "/") {
				return fmt.Errorf("invalid target repository %q, expected OWNER/REPO", args[1])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}
			mover, ok := forge.(forges.IssueMover)
			if !ok {
				return notSupported(forges.ErrNotSupported, "moving issues")
			}

			moved, err := mover.MoveIssue(cmd.Context(), owner, repoName, number, targetOwner, targetRepo)
			if err != nil {
				return fmt.Errorf("moving issue #%d: %w", number, err)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(moved)
			}
			_, _ = fmt.Fprintf(os.Stdout, "Moved #%d to %s/%s#%d\n", number, output.Sanitize(moved.Owner), output.Sanitize(moved.Repo), moved.Number)
			_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(moved.HTMLURL))
			return nil
		},
	}
}
