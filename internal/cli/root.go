package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

var (
	flagRepo      string
	flagForgeType string
	flagHost      string
	flagOutput    string
	flagRemote    string
	flagReadOnly  bool
)

var rootCmd = &cobra.Command{
	Use:          "forge",
	Short:        "Work with git forges from the command line",
	Long:         "Supports GitHub, GitLab, Gitea, Forgejo, Arbinel, Bitbucket Cloud, Gerrit, and Tangled through a single interface.",
	SilenceUsage: true,
	// Parse the global flags that come before a subcommand at the root, so
	// "forge --host X git ..." keeps --host out of the arguments handed to
	// git, which parses no flags of its own.
	TraverseChildren: true,
	// With TraverseChildren cobra no longer rejects an unknown command
	// itself, so the root does: no arguments shows the help, as before, and
	// anything else is the error cobra used to give.
	Args: unknownCommandArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		cfg, _ := config.Load()
		if cfg != nil {
			if !cmd.Flags().Changed("output") && cfg.Default.Output != "" {
				flagOutput = cfg.Default.Output
			}
		}

		remote := ""
		if cfg != nil && cfg.Default.Remote != "" {
			remote = cfg.Default.Remote
		}
		if cmd.Flags().Changed("remote") && flagRemote != "" {
			remote = flagRemote
		}
		if remote == "" {
			resolve.UseDefaultRemote()
		} else {
			resolve.SetRemote(remote)
		}
		resolve.SetHost(flagHost)
		resolve.SetForgeType(flagForgeType)

		readOnly := flagReadOnly
		if v := os.Getenv("FORGE_READ_ONLY"); v != "" && !cmd.Flags().Changed("read-only") {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("invalid FORGE_READ_ONLY value %q: use true or false", v)
			}
			readOnly = b
		}
		resolve.SetReadOnly(readOnly)
		return nil
	},
}

// unknownCommandArgs rejects positional arguments to the root command with
// the message, suggestions and usage hint cobra prints for a mistyped command.
func unknownCommandArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "unknown command %q for %q", args[0], cmd.CommandPath())
	if suggestions := cmd.SuggestionsFor(args[0]); len(suggestions) > 0 {
		b.WriteString("\n\nDid you mean this?\n")
		for _, s := range suggestions {
			fmt.Fprintf(&b, "\t%v\n", s)
		}
	}
	fmt.Fprintf(&b, "\nRun '%v --help' for usage.", cmd.CommandPath())
	return errors.New(b.String())
}

func Execute() error {
	resolve.SetUserAgent("forge/" + Version)
	return rootCmd.Execute()
}

// Root returns the full command tree.
func Root() *cobra.Command {
	return rootCmd
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&flagRepo, "repo", "R", "", "Select a repository (OWNER/REPO, HOST/OWNER/REPO or rad:<RID>)")
	rootCmd.PersistentFlags().StringVar(&flagForgeType, "forge-type", "", "Force forge type: github, gitlab, gitea, forgejo, arbinel, bitbucket, gerrit, tangled, radicle")
	rootCmd.PersistentFlags().StringVar(&flagHost, "host", "", "Force forge host (e.g. gitea.com, http://forgejo.local:3000); overrides FORGE_HOST and remote detection")
	rootCmd.PersistentFlags().StringVarP(&flagOutput, "output", "o", "table", "Output format: table, json, plain")
	rootCmd.PersistentFlags().StringVar(&flagRemote, "remote", "", "Git remote to use when --repo (-R) is not specified (default from config, otherwise origin)")
	_ = rootCmd.RegisterFlagCompletionFunc("remote", completeRemoteNames)
	rootCmd.PersistentFlags().BoolVar(&flagReadOnly, "read-only", false, "Refuse API requests that could modify the forge (also FORGE_READ_ONLY=true)")
}

// completeRemoteNames completes --remote with the names from 'git remote'.
func completeRemoteNames(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	remotes, err := git.Remotes(cmd.Context(), "")
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, name := range remotes {
		if strings.HasPrefix(name, toComplete) {
			names = append(names, name)
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

// notSupported wraps ErrNotSupported with a user-friendly message
// describing which feature isn't available.
func notSupported(err error, feature string) error {
	if errors.Is(err, forges.ErrNotSupported) {
		return fmt.Errorf("%s is not supported by this forge", feature)
	}
	return err
}

// repoDisplayName formats a repository for prompts and messages. Forges
// without owners, such as Radicle, show just the repository ID.
func repoDisplayName(owner, repo string) string {
	if owner == "" {
		return repo
	}
	return owner + "/" + repo
}

func printer() *output.Printer {
	return &output.Printer{
		Format: output.ParseFormat(flagOutput),
		Out:    os.Stdout,
	}
}
