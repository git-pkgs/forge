package cli

import "github.com/spf13/cobra"

var remoteCmd = &cobra.Command{
	Use:   "remote",
	Short: "Manage Git remotes",
}

func init() {
	rootCmd.AddCommand(remoteCmd)
	remoteCmd.AddCommand(remoteStatusCmd())
	remoteCmd.AddCommand(remoteListCmd())
}
