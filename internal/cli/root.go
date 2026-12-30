package cli

import (
	"context"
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

	// followGitPushRemote is true when follow-branch-remote is on and no remote was
	// chosen with --remote or the remote setting, so pushes follow Git's own
	// push remote settings.
	followGitPushRemote bool
)

var rootCmd = &cobra.Command{
	Use:          "forge",
	Short:        "Work with git forges from the command line",
	Long:         "Supports GitHub, GitLab, Gitea, Forgejo, Arbinel, Bitbucket Cloud, Gerrit, and Tangled through a single interface.",
	SilenceUsage: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		cfg, _ := config.Load()
		if cfg != nil {
			if !cmd.Flags().Changed("output") && cfg.Default.Output != "" {
				flagOutput = cfg.Default.Output
			}
		}

		remote := ""
		if cmd.Flags().Changed("remote") {
			remote = flagRemote
		}
		followGitPushRemote = cfg != nil && cfg.Default.FollowBranchRemote && cfg.Default.Remote == "" && remote == ""
		remote = initialRemoteName(cmd.Context(), "", cfg, remote)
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

// initialRemoteName picks the git remote used when -R is not given. An explicit
// --remote wins, then the configured default remote, then, only when
// follow-branch-remote is on, the remote the current branch tracks. An empty
// result means the usual default (origin).
func initialRemoteName(ctx context.Context, dir string, cfg *config.Config, flagRemote string) string {
	if flagRemote != "" {
		return flagRemote
	}
	if cfg == nil {
		return ""
	}
	if cfg.Default.Remote != "" {
		return cfg.Default.Remote
	}
	if !cfg.Default.FollowBranchRemote {
		return ""
	}
	branch, err := git.CurrentBranch(ctx, dir)
	if err != nil || branch == "" {
		return ""
	}
	return git.TrackingRemote(ctx, dir, branch)
}

// choosePushRemote returns the remote to push branch to. With follow set it
// follows Git's push remote settings and falls back to the selected remote when
// Git has none. The pull request target is resolved separately.
func choosePushRemote(ctx context.Context, dir, branch string, follow bool, selected string) string {
	if !follow {
		return selected
	}
	if r := git.PushRemoteFor(ctx, dir, branch); r != "" {
		return r
	}
	return selected
}

func pushRemote(ctx context.Context, branch string) string {
	return choosePushRemote(ctx, "", branch, followGitPushRemote, resolve.RemoteName())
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
