package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

const (
	defaultRepoLimit   = 100
	maxDescLength      = 60
	truncatedDescLen   = 57
	defaultForkLimit   = 30
	defaultSearchLimit = 30
)

var repoCmd = &cobra.Command{
	Use:   "repo",
	Short: "Manage repositories",
}

// gitCloneArgs builds the argv for git clone. The -- separator stops git
// from parsing a server-supplied CloneURL as an option (a malicious forge
// could otherwise return something like --upload-pack=...).
func gitCloneArgs(url string, dest string, gitFlags []string) []string {
	args := append([]string{"clone"}, gitFlags...)
	args = append(args, "--", url)
	if dest != "" {
		args = append(args, dest)
	}
	return args
}

// cloneURL returns the appropriate clone URL based on the configured git protocol.
// Falls back to the other URL if the preferred one is empty.
func cloneURL(domain, httpsURL, sshURL string) string {
	if config.GitProtocolFor(domain) == "ssh" {
		if sshURL != "" {
			return sshURL
		}
		return httpsURL
	}
	if httpsURL != "" {
		return httpsURL
	}
	return sshURL
}

func init() {
	rootCmd.AddCommand(repoCmd)
	repoCmd.AddCommand(repoViewCmd())
	repoCmd.AddCommand(repoListCmd())
	repoCmd.AddCommand(repoCreateCmd())
	repoCmd.AddCommand(repoEditCmd())
	repoCmd.AddCommand(repoDeleteCmd())
	repoCmd.AddCommand(repoForkCmd())
	repoCmd.AddCommand(repoCloneCmd())
	repoCmd.AddCommand(repoForksCmd())
	repoCmd.AddCommand(repoSearchCmd())
	repoCmd.AddCommand(repoContributorsCmd())
}

func repoViewCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "view [OWNER/REPO]",
		Short: "View repository details",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := flagRepo
			if len(args) > 0 {
				repo = args[0]
			}

			forge, owner, repoName, _, err := resolve.Repo(repo, flagForgeType)
			if err != nil {
				return err
			}

			r, err := forge.Repos().Get(cmd.Context(), owner, repoName)
			if err != nil {
				return fmt.Errorf("getting repo %s: %w", repoDisplayName(owner, repoName), err)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(r)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", output.Sanitize(r.FullName))
			if r.Description != "" {
				_, _ = fmt.Fprintf(os.Stdout, "%s\n", output.Sanitize(r.Description))
			}
			_, _ = fmt.Fprintln(os.Stdout)

			if r.HTMLURL != "" {
				_, _ = fmt.Fprintf(os.Stdout, "URL:       %s\n", r.HTMLURL)
			}
			if r.Language != "" {
				_, _ = fmt.Fprintf(os.Stdout, "Language:  %s\n", r.Language)
			}
			if r.License != "" {
				_, _ = fmt.Fprintf(os.Stdout, "License:   %s\n", r.License)
			}
			if r.DefaultBranch != "" {
				_, _ = fmt.Fprintf(os.Stdout, "Branch:    %s\n", r.DefaultBranch)
			}

			var flags []string
			if r.Private {
				flags = append(flags, "private")
			}
			if r.Fork {
				flags = append(flags, "fork")
			}
			if r.Archived {
				flags = append(flags, "archived")
			}
			if len(flags) > 0 {
				_, _ = fmt.Fprintf(os.Stdout, "Flags:     %s\n", strings.Join(flags, ", "))
			}

			_, _ = fmt.Fprintf(os.Stdout, "Stars:     %d\n", r.StargazersCount)
			_, _ = fmt.Fprintf(os.Stdout, "Forks:     %d\n", r.ForksCount)
			_, _ = fmt.Fprintf(os.Stdout, "Issues:    %d\n", r.OpenIssuesCount)

			return nil
		},
	}
}

func repoListCmd() *cobra.Command {
	var (
		flagLimit        int
		flagNoArchived   bool
		flagNoForks      bool
		flagArchivedOnly bool
		flagForksOnly    bool
	)

	cmd := &cobra.Command{
		Use:   "list <owner>",
		Short: "List repositories",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			owner := args[0]

			domain := domainFromFlags()
			forge, err := resolve.ForgeForDomain(domain)
			if err != nil {
				return err
			}

			opts := forges.ListRepoOpts{
				Limit: flagLimit,
			}
			if flagNoArchived {
				opts.Archived = forges.ArchivedExclude
			}
			if flagArchivedOnly {
				opts.Archived = forges.ArchivedOnly
			}
			if flagNoForks {
				opts.Forks = forges.ForkExclude
			}
			if flagForksOnly {
				opts.Forks = forges.ForkOnly
			}

			repos, err := forge.Repos().List(cmd.Context(), owner, opts)
			if err != nil {
				return err
			}
			if flagLimit > 0 && len(repos) > flagLimit {
				repos = repos[:flagLimit]
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(repos)
			}

			if p.Format == output.Plain {
				lines := make([]string, len(repos))
				for i, r := range repos {
					lines[i] = r.FullName
				}
				p.PrintPlain(lines)
				return nil
			}

			headers := []string{"NAME", "DESCRIPTION", "LANGUAGE", "STARS"}
			rows := make([][]string, len(repos))
			for i, r := range repos {
				desc := r.Description
				if len(desc) > maxDescLength {
					desc = desc[:truncatedDescLen] + "..."
				}
				rows[i] = []string{
					r.FullName,
					desc,
					r.Language,
					strconv.Itoa(r.StargazersCount),
				}
			}
			p.PrintTable(headers, rows)
			return nil
		},
	}

	cmd.Flags().IntVarP(&flagLimit, "limit", "L", defaultRepoLimit, "Maximum number of repos to return")
	cmd.Flags().BoolVar(&flagNoArchived, "no-archived", false, "Exclude archived repos")
	cmd.Flags().BoolVar(&flagNoForks, "no-forks", false, "Exclude forked repos")
	cmd.Flags().BoolVar(&flagArchivedOnly, "archived", false, "Only show archived repos")
	cmd.Flags().BoolVar(&flagForksOnly, "forks", false, "Only show forked repos")
	return cmd
}

func repoCreateCmd() *cobra.Command {
	var (
		flagDescription   string
		flagPrivate       bool
		flagPublic        bool
		flagInternal      bool
		flagClone         bool
		flagInit          bool
		flagReadme        bool
		flagGitignore     string
		flagLicense       string
		flagDefaultBranch string
		flagOwner         string
		flagAddRemote     string
		flagPush          bool
	)

	cmd := &cobra.Command{
		Use:   "create [<name>]",
		Short: "Create a new repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]

			// Check everything that can be checked before the repository is
			// created, so a bad request can't leave an orphaned repository.
			addRemote := cmd.Flags().Changed("add-remote")
			pushBranch := ""
			if flagPush && !addRemote {
				return fmt.Errorf("--push needs --add-remote")
			}
			if addRemote {
				if err := checkNewRemoteName(cmd.Context(), flagAddRemote); err != nil {
					return err
				}
			}
			if flagPush {
				for _, c := range []struct {
					flag string
					set  bool
				}{{"init", flagInit}, {"readme", flagReadme}, {"gitignore", flagGitignore != ""}, {"license", flagLicense != ""}} {
					if c.set {
						return fmt.Errorf("--push can't be combined with --%s: the new repository would start with commits this checkout doesn't have", c.flag)
					}
				}
				branch, err := git.CurrentBranch(cmd.Context(), "")
				if err != nil {
					return err
				}
				if branch == "" {
					return fmt.Errorf("--push needs a branch to push, but this checkout is not on a branch")
				}
				if !git.HasCommits(cmd.Context(), "") {
					return fmt.Errorf("--push needs a commit to push, but branch %q has no commits", branch)
				}
				pushBranch = branch
			}

			domain := domainFromFlags()
			forge, err := resolve.ForgeForDomain(domain)
			if err != nil {
				return err
			}

			opts := forges.CreateRepoOpts{
				Name:          name,
				Description:   flagDescription,
				Init:          flagInit,
				Readme:        flagReadme,
				Gitignore:     flagGitignore,
				License:       flagLicense,
				DefaultBranch: flagDefaultBranch,
				Owner:         flagOwner,
			}

			visCount := 0
			if flagPrivate {
				visCount++
			}
			if flagPublic {
				visCount++
			}
			if flagInternal {
				visCount++
			}
			if visCount > 1 {
				return fmt.Errorf("--private, --public, and --internal are mutually exclusive")
			}

			switch {
			case flagPrivate:
				opts.Visibility = forges.VisibilityPrivate
			case flagInternal:
				opts.Visibility = forges.VisibilityInternal
			case flagPublic:
				opts.Visibility = forges.VisibilityPublic
			}

			repo, err := forge.Repos().Create(cmd.Context(), opts)
			if err != nil {
				return err
			}

			if addRemote {
				url := cloneURL(domain, repo.CloneURL, repo.SSHURL)
				if url == "" {
					return fmt.Errorf("repository created at %s, but it has no clone URL to add as remote %q", repo.HTMLURL, flagAddRemote)
				}
				if err := git.AddRemote(cmd.Context(), "", flagAddRemote, url); err != nil {
					return fmt.Errorf("repository created at %s, but adding remote %q failed: %w", repo.HTMLURL, flagAddRemote, err)
				}
				_, _ = fmt.Fprintf(os.Stderr, "Added remote %s (%s)\n", flagAddRemote, url)
				if pushBranch != "" {
					if err := git.PushBranchOnly(cmd.Context(), "", flagAddRemote, pushBranch); err != nil {
						return fmt.Errorf("repository created at %s and remote %q added, but the push failed: %w", repo.HTMLURL, flagAddRemote, err)
					}
				}
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(repo)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", repo.HTMLURL)

			if flagClone {
				if url := cloneURL(domain, repo.CloneURL, repo.SSHURL); url != "" {
					cloneCmd := exec.CommandContext(cmd.Context(), "git", gitCloneArgs(url, "", nil)...)
					cloneCmd.Stdout = os.Stdout
					cloneCmd.Stderr = os.Stderr
					return cloneCmd.Run()
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&flagAddRemote, "add-remote", "", "Add the new repository as a Git remote with this name in the current checkout")
	cmd.Flags().BoolVar(&flagPush, "push", false, "Push the current branch to the new remote (needs --add-remote)")
	cmd.Flags().StringVarP(&flagDescription, "description", "d", "", "Repository description")
	cmd.Flags().BoolVar(&flagPrivate, "private", false, "Make private")
	cmd.Flags().BoolVar(&flagPublic, "public", false, "Make public")
	cmd.Flags().BoolVar(&flagInternal, "internal", false, "Make internal")
	cmd.Flags().BoolVarP(&flagClone, "clone", "c", false, "Clone after creation")
	cmd.Flags().BoolVar(&flagInit, "init", false, "Initialize with default branch")
	cmd.Flags().BoolVar(&flagReadme, "readme", false, "Add a README")
	cmd.Flags().StringVarP(&flagGitignore, "gitignore", "g", "", "Gitignore template")
	cmd.Flags().StringVar(&flagLicense, "license", "", "License template")
	cmd.Flags().StringVar(&flagDefaultBranch, "default-branch", "", "Default branch name")
	cmd.Flags().StringVar(&flagOwner, "owner", "", "Owner or group")
	cmd.MarkFlagsMutuallyExclusive("clone", "add-remote")
	return cmd
}

func repoEditCmd() *cobra.Command {
	var (
		flagDescription   string
		flagHomepage      string
		flagDefaultBranch string
		flagPrivate       bool
		flagPublic        bool
	)

	cmd := &cobra.Command{
		Use:   "edit [OWNER/REPO]",
		Short: "Edit repository settings",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := flagRepo
			if len(args) > 0 {
				repo = args[0]
			}

			forge, owner, repoName, _, err := resolve.Repo(repo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.EditRepoOpts{}
			if cmd.Flags().Changed("description") {
				opts.Description = &flagDescription
			}
			if cmd.Flags().Changed("homepage") {
				opts.Homepage = &flagHomepage
			}
			if cmd.Flags().Changed("default-branch") {
				opts.DefaultBranch = &flagDefaultBranch
			}
			if flagPrivate && flagPublic {
				return fmt.Errorf("--private and --public are mutually exclusive")
			}
			if flagPrivate {
				opts.Visibility = forges.VisibilityPrivate
			}
			if flagPublic {
				opts.Visibility = forges.VisibilityPublic
			}

			r, err := forge.Repos().Edit(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return err
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(r)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", r.HTMLURL)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagDescription, "description", "d", "", "New description")
	cmd.Flags().StringVar(&flagHomepage, "homepage", "", "New homepage URL")
	cmd.Flags().StringVar(&flagDefaultBranch, "default-branch", "", "New default branch")
	cmd.Flags().BoolVar(&flagPrivate, "private", false, "Make private")
	cmd.Flags().BoolVar(&flagPublic, "public", false, "Make public")
	return cmd
}

func repoDeleteCmd() *cobra.Command {
	var flagYes bool

	cmd := &cobra.Command{
		Use:   "delete [OWNER/REPO]",
		Short: "Delete a repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := flagRepo
			if len(args) > 0 {
				repo = args[0]
			}

			forge, owner, repoName, _, err := resolve.Repo(repo, flagForgeType)
			if err != nil {
				return err
			}

			if !flagYes {
				if err := confirm(fmt.Sprintf("Delete %s? This cannot be undone. [y/N] ", repoDisplayName(owner, repoName))); err != nil {
					return err
				}
			}

			if err := forge.Repos().Delete(cmd.Context(), owner, repoName); err != nil {
				return fmt.Errorf("deleting repo %s: %w", repoDisplayName(owner, repoName), err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Deleted %s\n", repoDisplayName(owner, repoName))
			return nil
		},
	}

	cmd.Flags().BoolVarP(&flagYes, "yes", "y", false, "Skip confirmation")
	return cmd
}

func repoForkCmd() *cobra.Command {
	var (
		flagOwner string
		flagName  string
		flagClone bool
		flagAdd   string
	)

	cmd := &cobra.Command{
		Use:   "fork [OWNER/REPO]",
		Short: "Fork a repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := flagRepo
			if len(args) > 0 {
				repo = args[0]
			}

			forge, owner, repoName, domain, err := resolve.Repo(repo, flagForgeType)
			if err != nil {
				return err
			}

			// Check the name before asking for the fork, so a bad name can't
			// leave a fork behind that was never added.
			if cmd.Flags().Changed("add-remote") {
				if err := checkNewRemoteName(cmd.Context(), flagAdd); err != nil {
					return err
				}
			}

			opts := forges.ForkRepoOpts{
				Owner: flagOwner,
				Name:  flagName,
			}

			r, err := forge.Repos().Fork(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return err
			}

			if cmd.Flags().Changed("add-remote") {
				url := cloneURL(domain, r.CloneURL, r.SSHURL)
				if url == "" {
					return fmt.Errorf("fork created at %s, but it has no clone URL to add as remote %q", r.HTMLURL, flagAdd)
				}
				if err := git.AddRemote(cmd.Context(), "", flagAdd, url); err != nil {
					return fmt.Errorf("fork created at %s, but adding remote %q failed: %w", r.HTMLURL, flagAdd, err)
				}
				_, _ = fmt.Fprintf(os.Stderr, "Added remote %s (%s)\n", flagAdd, url)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(r)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", r.HTMLURL)

			if flagClone {
				if url := cloneURL(domain, r.CloneURL, r.SSHURL); url != "" {
					cloneCmd := exec.CommandContext(cmd.Context(), "git", gitCloneArgs(url, "", nil)...)
					cloneCmd.Stdout = os.Stdout
					cloneCmd.Stderr = os.Stderr
					return cloneCmd.Run()
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&flagOwner, "owner", "", "Target owner/org for the fork")
	cmd.Flags().StringVar(&flagName, "name", "", "Name for the fork")
	cmd.Flags().BoolVarP(&flagClone, "clone", "c", false, "Clone the fork after creation")
	cmd.Flags().StringVar(&flagAdd, "add-remote", "", "Add the fork as a Git remote with this name in the current checkout")
	cmd.MarkFlagsMutuallyExclusive("clone", "add-remote")
	return cmd
}

func repoCloneCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "clone <OWNER/REPO> [PATH] [-- <gitflags>...]",
		Short: "Clone a repository locally",
		RunE: func(cmd *cobra.Command, args []string) error {
			dashIdx := cmd.ArgsLenAtDash()
			positional := len(args)
			if dashIdx != -1 {
				positional = dashIdx
			}
			if positional < 1 {
				return fmt.Errorf("repository argument required")
			}
			if positional > 2 {
				return fmt.Errorf("accepts at most 2 arg(s) before --, received %d", positional)
			}

			repoArg := args[0]
			var dest string
			if positional > 1 {
				dest = args[1]
			}
			var gitFlags []string
			if dashIdx != -1 {
				gitFlags = args[dashIdx:]
			}

			forge, owner, repoName, domain, err := resolve.Repo(repoArg, flagForgeType)
			if err != nil {
				return err
			}

			r, err := forge.Repos().Get(cmd.Context(), owner, repoName)
			if err != nil {
				return err
			}

			url := cloneURL(domain, r.CloneURL, r.SSHURL)
			if url == "" {
				url = r.HTMLURL + ".git"
			}

			cloneCmd := exec.CommandContext(cmd.Context(), "git", gitCloneArgs(url, dest, gitFlags)...)
			cloneCmd.Stdout = os.Stdout
			cloneCmd.Stderr = os.Stderr
			return cloneCmd.Run()
		},
	}
}

func repoForksCmd() *cobra.Command {
	var (
		flagLimit int
		flagSort  string
	)

	cmd := &cobra.Command{
		Use:   "forks [OWNER/REPO]",
		Short: "List forks of a repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := flagRepo
			if len(args) > 0 {
				repo = args[0]
			}

			forge, owner, repoName, _, err := resolve.Repo(repo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.ListForksOpts{
				Sort:  flagSort,
				Limit: flagLimit,
			}

			forks, err := forge.Repos().ListForks(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return notSupported(err, "list forks")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(forks)
			}

			if p.Format == output.Plain {
				lines := make([]string, len(forks))
				for i, r := range forks {
					lines[i] = r.FullName
				}
				p.PrintPlain(lines)
				return nil
			}

			headers := []string{"NAME", "DESCRIPTION", "STARS"}
			rows := make([][]string, len(forks))
			for i, r := range forks {
				desc := r.Description
				if len(desc) > maxDescLength {
					desc = desc[:truncatedDescLen] + "..."
				}
				rows[i] = []string{
					r.FullName,
					desc,
					strconv.Itoa(r.StargazersCount),
				}
			}
			p.PrintTable(headers, rows)
			return nil
		},
	}

	cmd.Flags().IntVarP(&flagLimit, "limit", "L", defaultForkLimit, "Maximum number of forks")
	cmd.Flags().StringVar(&flagSort, "sort", "", "Sort order (newest, oldest, stargazers, watchers)")
	return cmd
}

func repoSearchCmd() *cobra.Command {
	var (
		flagLimit int
		flagSort  string
		flagOrder string
	)

	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search for repositories",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			domain := domainFromFlags()
			forge, err := resolve.ForgeForDomain(domain)
			if err != nil {
				return err
			}

			opts := forges.SearchRepoOpts{
				Query:   args[0],
				Sort:    flagSort,
				Order:   flagOrder,
				Limit:   flagLimit,
				PerPage: flagLimit,
			}

			repos, err := forge.Repos().Search(cmd.Context(), opts)
			if err != nil {
				return notSupported(err, "repository search")
			}
			if flagLimit > 0 && len(repos) > flagLimit {
				repos = repos[:flagLimit]
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(repos)
			}

			if p.Format == output.Plain {
				lines := make([]string, len(repos))
				for i, r := range repos {
					lines[i] = r.FullName
				}
				p.PrintPlain(lines)
				return nil
			}

			headers := []string{"NAME", "DESCRIPTION", "STARS"}
			rows := make([][]string, len(repos))
			for i, r := range repos {
				desc := r.Description
				if len(desc) > maxDescLength {
					desc = desc[:truncatedDescLen] + "..."
				}
				rows[i] = []string{
					r.FullName,
					desc,
					strconv.Itoa(r.StargazersCount),
				}
			}
			p.PrintTable(headers, rows)
			return nil
		},
	}

	cmd.Flags().IntVarP(&flagLimit, "limit", "L", defaultSearchLimit, "Maximum number of results")
	cmd.Flags().StringVar(&flagSort, "sort", "", "Sort field (stars, forks, updated)")
	cmd.Flags().StringVar(&flagOrder, "order", "", "Sort order (asc, desc)")
	return cmd
}

func repoContributorsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "contributors [OWNER/REPO]",
		Short: "List repository contributors",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := flagRepo
			if len(args) > 0 {
				repo = args[0]
			}

			f, owner, repoName, _, err := resolve.Repo(repo, flagForgeType)
			if err != nil {
				return err
			}

			contributors, err := f.Repos().ListContributors(cmd.Context(), owner, repoName)
			if err != nil {
				return notSupported(err, "list contributors")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(contributors)
			}

			if p.Format == output.Plain {
				lines := make([]string, len(contributors))
				for i, c := range contributors {
					name := c.Login
					if name == "" {
						name = c.Name
					}
					lines[i] = name
				}
				p.PrintPlain(lines)
				return nil
			}

			headers := []string{"LOGIN", "CONTRIBUTIONS", "NAME", "EMAIL"}
			rows := make([][]string, len(contributors))
			for i, c := range contributors {
				rows[i] = []string{
					c.Login,
					strconv.Itoa(c.Contributions),
					c.Name,
					c.Email,
				}
			}
			p.PrintTable(headers, rows)
			return nil
		},
	}
	return cmd
}

func domainFromFlags() string {
	return resolve.Domain(flagForgeType)
}

// checkNewRemoteName fails unless name can be added as a new remote of the
// current repository: it must be a usable name, there must be a repository,
// and no remote may have that name yet.
func checkNewRemoteName(ctx context.Context, name string) error {
	if name == "" {
		return fmt.Errorf("--add-remote must not be empty")
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("--add-remote name %q must not start with a dash", name)
	}
	remotes, err := git.Remotes(ctx, "")
	if err != nil {
		return fmt.Errorf("--add-remote needs a git repository: %w", err)
	}
	if slices.Contains(remotes, name) {
		return fmt.Errorf("remote %q already exists", name)
	}
	return nil
}
