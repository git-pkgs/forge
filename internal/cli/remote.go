package cli

import (
	"fmt"
	"slices"

	"github.com/git-pkgs/forge/internal/git"
	"github.com/spf13/cobra"
)

var remoteCmd = &cobra.Command{
	Use:   "remote",
	Short: "Manage the Git remotes forge uses",
}

func init() {
	rootCmd.AddCommand(remoteCmd)
	remoteCmd.AddCommand(remoteSetDefaultCmd())
}

func remoteSetDefaultCmd() *cobra.Command {
	var flagUnset bool

	cmd := &cobra.Command{
		Use:               "set-default <remote>",
		ValidArgsFunction: completeRemoteNames,
		Short:             "Choose the default remote for this checkout",
		Long: `Save the Git remote forge reads for this checkout in its local Git config
(forge.remote), so a fork checkout can default to upstream without touching the
project's .forge file or the user config.

An explicit --remote still wins. The choice takes priority over the default
remote in the config file. Use --unset to remove it and fall back to the
configured default.`,
		Example: `  forge remote set-default upstream
  forge remote set-default --unset`,
		Args: func(cmd *cobra.Command, args []string) error {
			if flagUnset {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if flagUnset {
				return git.UnsetDefaultRemote(ctx, "")
			}

			name := args[0]
			remotes, err := git.Remotes(ctx, "")
			if err != nil {
				return fmt.Errorf("listing remotes (not in a git repository?): %w", err)
			}
			if !slices.Contains(remotes, name) {
				return fmt.Errorf("no remote named %q in this repository", name)
			}
			return git.SetDefaultRemote(ctx, "", name)
		},
	}

	cmd.Flags().BoolVar(&flagUnset, "unset", false, "Remove the default remote chosen for this checkout")
	return cmd
}
