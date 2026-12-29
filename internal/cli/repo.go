package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	defaultRepoLimit    = 100
	maxDescLength       = 60
	truncatedDescLen    = 57
	defaultForkLimit    = 30
	defaultSearchLimit  = 30
	defaultSourceRemote = "origin"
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

// sourceRepo is an existing local repository that a newly created remote
// repository gets attached to.
type sourceRepo struct {
	dir        string // working tree root
	remoteName string
	pushBranch string // empty when nothing should be pushed
}

// checkSourceRepo validates everything that can be checked locally, so a
// repository isn't created on the forge only to fail at the git step.
func checkSourceRepo(ctx context.Context, path, remoteName string, push bool) (*sourceRepo, error) {
	if remoteName == "" {
		return nil, fmt.Errorf("--remote-name cannot be empty")
	}

	dir, err := git.TopLevel(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("%s is not a git repository with a working tree; run `git init` there first", path)
	}

	remotes, err := git.Remotes(ctx, dir)
	if err != nil {
		return nil, err
	}
	if slices.Contains(remotes, remoteName) {
		return nil, fmt.Errorf("remote %q already exists in %s; use --remote-name to specify a different name", remoteName, dir)
	}

	src := &sourceRepo{dir: dir, remoteName: remoteName}
	if push {
		if !git.HasCommits(ctx, dir) {
			return nil, fmt.Errorf("--push needs something to push, but %s has no commits", dir)
		}
		branch, err := git.CurrentBranch(ctx, dir)
		if err != nil {
			return nil, err
		}
		if branch == "" {
			return nil, fmt.Errorf("--push needs a checked out branch, but HEAD is detached in %s", dir)
		}
		src.pushBranch = branch
	}
	return src, nil
}

// link adds url as a remote of the source repository and pushes the current
// branch when that was requested. Progress goes to stderr, leaving stdout to
// the repository URL or JSON.
func (s *sourceRepo) link(ctx context.Context, url string) error {
	if url == "" {
		return fmt.Errorf("the repository was created, but the forge returned no clone URL to add as remote %q", s.remoteName)
	}
	if err := git.AddRemote(ctx, s.dir, s.remoteName, url); err != nil {
		return fmt.Errorf("the repository was created, but adding remote %q failed: %w", s.remoteName, err)
	}
	_, _ = fmt.Fprintf(os.Stderr, "Added remote %s %s\n", s.remoteName, url)

	if s.pushBranch == "" {
		return nil
	}
	if err := git.PushBranch(ctx, s.dir, s.remoteName, s.pushBranch); err != nil {
		return fmt.Errorf("the repository was created and remote %q added, but %w", s.remoteName, err)
	}
	_, _ = fmt.Fprintf(os.Stderr, "Pushed %s to %s\n", s.pushBranch, s.remoteName)
	return nil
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
		flagSource        string
		flagRemoteName    string
		flagPush          bool
	)

	cmd := &cobra.Command{
		Use:   "create [<name>]",
		Short: "Create a new repository",
		Long: `Create a new repository on the forge.

With --source, the new repository is added as a remote of an existing local
git repository instead of being cloned. The name defaults to the directory
name of that repository, and --push also pushes the current branch.`,
		Example: `  forge repo create my-project --private
  forge repo create my-project --clone
  forge repo create --source . --push
  forge repo create my-project --source ~/src/thing --remote-name upstream`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()

			var name string
			if len(args) > 0 {
				name = args[0]
			}

			var source *sourceRepo
			switch {
			case flagSource != "":
				if flagClone {
					return fmt.Errorf("--source and --clone are mutually exclusive")
				}
				// Content the forge generates would become a history the
				// local repository doesn't share.
				if flagInit || flagReadme || flagGitignore != "" || flagLicense != "" {
					return fmt.Errorf("--init, --readme, --gitignore, and --license cannot be used with --source")
				}
				var err error
				if source, err = checkSourceRepo(ctx, flagSource, flagRemoteName, flagPush); err != nil {
					return err
				}
				if name == "" {
					name = filepath.Base(source.dir)
				}
			case flagPush:
				return fmt.Errorf("--push requires --source")
			case cmd.Flags().Changed("remote-name"):
				return fmt.Errorf("--remote-name requires --source")
			case name == "":
				return fmt.Errorf("repository name required (or use --source to name it after a local repository)")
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

			p := printer()
			if p.Format == output.JSON {
				if err := p.PrintJSON(repo); err != nil {
					return err
				}
			} else {
				_, _ = fmt.Fprintf(os.Stdout, "%s\n", repo.HTMLURL)
			}

			if source != nil {
				url := cloneURL(domain, repo.CloneURL, repo.SSHURL)
				if url == "" && repo.HTMLURL != "" {
					url = repo.HTMLURL + ".git"
				}
				return source.link(ctx, url)
			}

			if p.Format == output.JSON {
				return nil
			}

			if flagClone {
				if url := cloneURL(domain, repo.CloneURL, repo.SSHURL); url != "" {
					cloneCmd := exec.CommandContext(ctx, "git", gitCloneArgs(url, "", nil)...)
					cloneCmd.Stdout = os.Stdout
					cloneCmd.Stderr = os.Stderr
					return cloneCmd.Run()
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVarP(&flagDescription, "description", "d", "", "Repository description")
	cmd.Flags().BoolVar(&flagPrivate, "private", false, "Make private")
	cmd.Flags().BoolVar(&flagPublic, "public", false, "Make public")
	cmd.Flags().BoolVar(&flagInternal, "internal", false, "Make internal")
	cmd.Flags().BoolVarP(&flagClone, "clone", "c", false, "Clone after creation")
	cmd.Flags().StringVarP(&flagSource, "source", "s", "", "Path to a local git repository to add the new repository to as a remote")
	cmd.Flags().StringVar(&flagRemoteName, "remote-name", defaultSourceRemote, "Name for the new remote (with --source)")
	cmd.Flags().BoolVar(&flagPush, "push", false, "Push the current branch to the new remote (with --source)")
	cmd.Flags().BoolVar(&flagInit, "init", false, "Initialize with default branch")
	cmd.Flags().BoolVar(&flagReadme, "readme", false, "Add a README")
	cmd.Flags().StringVarP(&flagGitignore, "gitignore", "g", "", "Gitignore template")
	cmd.Flags().StringVar(&flagLicense, "license", "", "License template")
	cmd.Flags().StringVar(&flagDefaultBranch, "default-branch", "", "Default branch name")
	cmd.Flags().StringVar(&flagOwner, "owner", "", "Owner or group")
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

			opts := forges.ForkRepoOpts{
				Owner: flagOwner,
				Name:  flagName,
			}

			r, err := forge.Repos().Fork(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return err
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
