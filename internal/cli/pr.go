package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

const (
	maxPRTitleLength = 60
	defaultPRLimit   = 30
)

var prCmd = &cobra.Command{
	Use:     "pr",
	Aliases: []string{"mr"},
	Short:   "Manage pull requests",
}

func init() {
	rootCmd.AddCommand(prCmd)
	prCmd.AddCommand(prViewCmd())
	prCmd.AddCommand(prListCmd())
	prCmd.AddCommand(prCreateCmd())
	prCmd.AddCommand(prCloseCmd())
	prCmd.AddCommand(prReopenCmd())
	prCmd.AddCommand(prEditCmd())
	prCmd.AddCommand(prMergeCmd())
	prCmd.AddCommand(prDiffCmd())
	prCmd.AddCommand(prCommentCmd())
	prCmd.AddCommand(prReactionsCmd())
	prCmd.AddCommand(prReactCmd())
	prCmd.AddCommand(prCheckoutCmd())
	prCmd.AddCommand(prChecksCmd())
	prCmd.AddCommand(prConflictsCmd())
	prCmd.AddCommand(prResolveCmd())
}

func prViewCmd() *cobra.Command {
	var (
		flagComments bool
		flagWeb      bool
		flagJSON     string
	)

	cmd := &cobra.Command{
		Use:   "view [<number>]",
		Short: "View a pull request",
		Long: `View a pull request by number, or view the PR for the current branch.

If no number is given, finds and displays the pull request whose head
branch matches the current git branch.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("json") {
				var hints []string
				hints = append(hints, "forge --output json pr view <number>")
				if strings.Contains(flagJSON, "comments") {
					hints = append(hints, "forge pr view --comments <number>")
				}
				if strings.Contains(flagJSON, "reviews") {
					hints = append(hints, "forge pr review list <number>")
				}
				return fmt.Errorf("--json is not supported; use --output json instead (field selection is not supported)\n\nTry: %s", strings.Join(hints, "\n     "))
			}

			forge, owner, repoName, domain, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			var number int
			if len(args) > 0 {
				number, err = strconv.Atoi(args[0])
				if err != nil {
					return fmt.Errorf("invalid PR number: %s", args[0])
				}
			} else {
				number, err = findPRForCurrentBranch(cmd.Context(), forge, domain, owner, repoName)
				if err != nil {
					return err
				}
			}

			pr, err := forge.PullRequests().Get(cmd.Context(), owner, repoName, number)
			if err != nil {
				return fmt.Errorf("getting PR #%d: %w", number, err)
			}

			if pr.State == "open" && pr.Head.Ref != "" && pr.Base.Ref != "" && pr.Head.Fork == nil {
				headBranch := pr.Head.Ref
				if exec.CommandContext(cmd.Context(), "git", "show-ref", "--verify", "--quiet", "refs/heads/"+headBranch).Run() == nil {
					_ = git.SetBaseBranch(cmd.Context(), "", headBranch, pr.Base.Ref)
				}
			}

			if flagWeb {
				return openBrowser(pr.HTMLURL, domain)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(pr)
			}

			printPRDetails(pr)

			if flagComments {
				comments, err := forge.PullRequests().ListComments(cmd.Context(), owner, repoName, number)
				if err != nil {
					return err
				}
				for _, c := range comments {
					_, _ = fmt.Fprintln(os.Stdout)
					_, _ = fmt.Fprintf(os.Stdout, "--- %s ---\n", output.Sanitize(c.Author.Login))
					_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(c.Body))
				}
			}

			return nil
		},
	}

	cmd.Flags().BoolVarP(&flagComments, "comments", "c", false, "Show comments")
	cmd.Flags().BoolVarP(&flagWeb, "web", "w", false, "Open in browser")
	cmd.Flags().StringVar(&flagJSON, "json", "", "Not supported; use --output json")
	cmd.Flags().Lookup("json").NoOptDefVal = " "
	_ = cmd.Flags().MarkHidden("json")
	return cmd
}

func printPRDetails(pr *forges.PullRequest) {
	_, _ = fmt.Fprintf(os.Stdout, "#%d %s\n", pr.Number, output.Sanitize(pr.Title))
	_, _ = fmt.Fprintf(os.Stdout, "State:   %s\n", pr.State)
	_, _ = fmt.Fprintf(os.Stdout, "Author:  %s\n", output.Sanitize(pr.Author.Login))
	_, _ = fmt.Fprintf(os.Stdout, "Branch:  %s -> %s\n", pr.Head.Ref, pr.Base.Ref)

	if pr.Draft {
		_, _ = fmt.Fprintln(os.Stdout, "Draft:   yes")
	}

	if len(pr.Reviewers) > 0 {
		names := make([]string, len(pr.Reviewers))
		for i, r := range pr.Reviewers {
			names[i] = output.Sanitize(r.Login)
		}
		_, _ = fmt.Fprintf(os.Stdout, "Review:  %s\n", strings.Join(names, ", "))
	}

	if len(pr.Labels) > 0 {
		names := make([]string, len(pr.Labels))
		for i, l := range pr.Labels {
			names[i] = output.Sanitize(l.Name)
		}
		_, _ = fmt.Fprintf(os.Stdout, "Labels:  %s\n", strings.Join(names, ", "))
	}

	if pr.Milestone != nil {
		_, _ = fmt.Fprintf(os.Stdout, "Mile:    %s\n", output.Sanitize(pr.Milestone.Title))
	}

	if pr.Additions > 0 || pr.Deletions > 0 {
		_, _ = fmt.Fprintf(os.Stdout, "Changes: +%d -%d (%d files)\n", pr.Additions, pr.Deletions, pr.ChangedFiles)
	}

	if pr.Body != "" {
		_, _ = fmt.Fprintln(os.Stdout)
		_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(pr.Body))
	}
}

func prListCmd() *cobra.Command {
	var allRemotes bool
	var (
		flagState  string
		flagAuthor string
		flagHead   string
		flagBase   string
		flagLabels []string
		flagLimit  int
		flagSort   string
		flagOrder  string
		flagWeb    bool
	)

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List pull requests",
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagWeb && !allRemotes {
				forge, owner, repoName, domain, err := resolve.Repo(flagRepo, flagForgeType)
				if err != nil {
					return err
				}

				repo, err := forge.Repos().Get(cmd.Context(), owner, repoName)
				if err != nil {
					return fmt.Errorf("getting repository: %w", err)
				}
				return openBrowser(forge.PullRequests().ListURL(repo.HTMLURL), domain)
			}

			opts := forges.ListPROpts{
				State:  flagState,
				Author: flagAuthor,
				Head:   flagHead,
				Base:   flagBase,
				Labels: flagLabels,
				Sort:   flagSort,
				Order:  flagOrder,
				Limit:  flagLimit,
			}

			fetch := func(forge forges.Forge, owner, repoName string) ([]forges.PullRequest, error) {
				entries, err := forge.PullRequests().List(cmd.Context(), owner, repoName, opts)
				if err != nil {
					return nil, fmt.Errorf("listing pull requests: %w", err)
				}
				return entries, nil
			}
			return runList(cmd, allRemotes, fetch, listFormat[forges.PullRequest]{
				headers: []string{"#", "TITLE", "AUTHOR", "HEAD", "UPDATED"},
				plain:   func(pr forges.PullRequest) string { return fmt.Sprintf("%d\t%s", pr.Number, output.Sanitize(pr.Title)) },
				columns: func(pr forges.PullRequest) []string {
					title := output.Sanitize(pr.Title)
					if len(title) > maxPRTitleLength {
						title = title[:maxPRTitleLength-3] + "..."
					}
					return []string{
						strconv.Itoa(pr.Number),
						title,
						output.Sanitize(pr.Author.Login),
						output.Sanitize(pr.Head.Ref),
						pr.UpdatedAt.Format("2006-01-02"),
					}
				},
				sourced: func(source listSource, pr forges.PullRequest) any {
					return struct {
						listSource
						forges.PullRequest
					}{source, pr}
				},
			})
		},
	}

	cmd.Flags().StringVarP(&flagState, "state", "s", "open", "Filter by state: open, closed, merged, all")
	cmd.Flags().StringVarP(&flagAuthor, "author", "A", "", "Filter by author")
	cmd.Flags().StringVar(&flagHead, "head", "", "Filter by head branch")
	cmd.Flags().StringVar(&flagBase, "base", "", "Filter by base branch")
	cmd.Flags().StringSliceVarP(&flagLabels, "label", "l", nil, "Filter by label")
	cmd.Flags().StringSliceVar(&flagLabels, "labels", nil, "Filter by label")
	_ = cmd.Flags().MarkHidden("labels")
	cmd.Flags().IntVarP(&flagLimit, "limit", "L", defaultPRLimit, "Maximum number of PRs")
	cmd.Flags().StringVar(&flagSort, "sort", "", "Sort by: created, updated")
	cmd.Flags().StringVar(&flagOrder, "order", "", "Sort order: asc, desc")
	cmd.Flags().BoolVarP(&flagWeb, "web", "w", false, "Open in browser")
	addAllRemotesFlag(cmd, &allRemotes)
	return cmd
}

func prCreateCmd() *cobra.Command {
	var (
		flagTitle      string
		flagBody       string
		flagHead       string
		flagBase       string
		flagDraft      bool
		flagFill       bool
		flagPush       bool
		flagPushRemote string
		flagReviewers  []string
		flagAssignees  []string
		flagLabels     []string
		flagMilestone  string
	)

	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"new"},
		Short:   "Create a pull request",
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagPush && resolve.ReadOnly() {
				return fmt.Errorf("--push cannot be used in read-only mode")
			}
			if flagPushRemote != "" && !flagPush {
				return fmt.Errorf("--push-remote requires --push")
			}
			if flagTitle == "" && !flagFill {
				return fmt.Errorf("--title is required")
			}
			if flagHead == "" {
				if !flagFill {
					return fmt.Errorf("--head is required")
				}
				current, err := git.CurrentBranch(cmd.Context(), "")
				if err != nil {
					return err
				}
				if current == "" {
					return fmt.Errorf("--head is required when not on a branch")
				}
				flagHead = current
			}

			forge, owner, repoName, domain, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}
			prService := forge.PullRequests()
			qualifiedHeadProvider, ok := prService.(forges.QualifiedPRHeadProvider)
			supportsQualifiedHeads := ok && qualifiedHeadProvider.SupportsQualifiedPRHeads()

			if flagFill {
				if flagBase == "" {
					flagBase, err = defaultBranch(cmd.Context(), forge, owner, repoName)
					if err != nil {
						return err
					}
				}
				title, body, err := fillFromCommits(cmd.Context(), baseRemote(cmd.Context(), domain, owner, repoName), flagBase, flagHead)
				if err != nil {
					return err
				}
				if flagTitle == "" {
					flagTitle = title
				}
				if !cmd.Flags().Changed("body") {
					flagBody = body
				}
			}

			localHead := flagHead
			pushRemote := flagPushRemote
			if pushRemote == "" {
				pushRemote = resolve.RemoteName()
			}
			if flagPush {
				// Only an explicit --push-remote fills in the head owner; with the
				// default remote an unqualified fork head is still rejected below.
				if flagPushRemote != "" {
					if err := requireRemote(cmd.Context(), flagPushRemote); err != nil {
						return err
					}
					flagHead, err = headForPushRemote(cmd.Context(), pushRemote, owner, flagHead, supportsQualifiedHeads)
					if err != nil {
						return err
					}
				}
				headOwner, localBranch, err := splitPRHead(flagHead)
				if err != nil {
					return err
				}
				if headOwner != "" && !supportsQualifiedHeads {
					return fmt.Errorf("qualified head %q is not supported by this forge; fork pushes require GitHub or Gitea", flagHead)
				}
				if err := validatePushRemote(cmd.Context(), pushRemote, domain, owner, repoName, headOwner, localBranch, supportsQualifiedHeads); err != nil {
					return err
				}
				if err := git.PushBranch(cmd.Context(), "", pushRemote, localBranch); err != nil {
					return fmt.Errorf("pushing head branch: %w", err)
				}
				// Skip forks: the poll probes the target repo, where a fork-pushed branch never appears.
				if headOwner == "" {
					waitForPushedBranch(cmd.Context(), forge.Commits(), owner, repoName, localBranch)
					if err := cmd.Context().Err(); err != nil {
						return err
					}
				}
				localHead = localBranch
			}

			opts := forges.CreatePROpts{
				Title:     flagTitle,
				Body:      flagBody,
				Head:      flagHead,
				Base:      flagBase,
				Draft:     flagDraft,
				Reviewers: flagReviewers,
				Assignees: flagAssignees,
				Labels:    flagLabels,
				Milestone: flagMilestone,
			}

			pr, err := prService.Create(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return fmt.Errorf("creating pull request: %w", err)
			}

			if localHead != "" && pr.Base.Ref != "" {
				_ = git.SetBaseBranch(cmd.Context(), "", localHead, pr.Base.Ref)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(pr)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", pr.HTMLURL)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagTitle, "title", "t", "", "PR title")
	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "PR body")
	cmd.Flags().StringVarP(&flagHead, "head", "H", "", "Head branch")
	cmd.Flags().StringVarP(&flagBase, "base", "B", "", "Base branch")
	cmd.Flags().BoolVarP(&flagDraft, "draft", "d", false, "Create as draft")
	cmd.Flags().BoolVarP(&flagFill, "fill", "f", false, "Fill title and body from commits; head defaults to the current branch and base to the default branch")
	cmd.Flags().BoolVar(&flagPush, "push", false, "Push the head branch before creating the PR")
	cmd.Flags().StringVar(&flagPushRemote, "push-remote", "", "Git remote to push the head branch to (default: the --remote choice); requires --push")
	_ = cmd.RegisterFlagCompletionFunc("push-remote", completeRemoteNames)
	cmd.Flags().StringSliceVarP(&flagReviewers, "reviewer", "r", nil, "Request a reviewer")
	cmd.Flags().StringSliceVarP(&flagAssignees, "assignee", "a", nil, "Assign to a user")
	cmd.Flags().StringSliceVarP(&flagLabels, "label", "l", nil, "Add a label")
	cmd.Flags().StringSliceVar(&flagLabels, "labels", nil, "Add a label")
	_ = cmd.Flags().MarkHidden("labels")
	cmd.Flags().StringVarP(&flagMilestone, "milestone", "m", "", "Assign to a milestone")
	return cmd
}

var pushVisibilityDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// waitForPushedBranch waits for a just-pushed branch to become visible to the
// forge API; new refs can replicate asynchronously (GitLab). Only not-found is retried.
func waitForPushedBranch(ctx context.Context, commits forges.CommitService, owner, repo, branch string) {
	for probe := 0; probe <= len(pushVisibilityDelays); probe++ {
		if probe > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pushVisibilityDelays[probe-1]):
			}
		}
		_, err := commits.ResolveCommit(ctx, owner, repo, branch)
		if errors.Is(err, forges.ErrNotFound) {
			continue // not visible yet; retry after the next delay
		}
		return // visible, or any other error: best-effort, stop waiting
	}
}

func defaultBranch(ctx context.Context, forge forges.Forge, owner, repo string) (string, error) {
	r, err := forge.Repos().Get(ctx, owner, repo)
	if err != nil {
		return "", fmt.Errorf("looking up default branch: %w", err)
	}
	if r.DefaultBranch == "" {
		return "", fmt.Errorf("repository has no default branch; use --base")
	}
	return r.DefaultBranch, nil
}

// baseRemote returns the first remote pointing at the target repository, so a
// fork checkout compares against upstream rather than a fork that may be behind.
func baseRemote(ctx context.Context, domain, owner, repo string) string {
	remotes, err := git.Remotes(ctx, "")
	if err == nil {
		for _, name := range remotes {
			d, o, r, err := resolve.PushRemoteRepo(ctx, name)
			if err == nil && strings.EqualFold(d, domain) && strings.EqualFold(o, owner) && strings.EqualFold(r, repo) {
				return name
			}
		}
	}
	return resolve.RemoteName()
}

// The remote's copy of base is preferred because the local branch is often stale.
func fillFromCommits(ctx context.Context, remote, base, head string) (title, body string, err error) {
	_, branch, err := splitPRHead(head)
	if err != nil {
		return "", "", err
	}

	baseRef := "refs/remotes/" + remote + "/" + base
	if !git.RefExists(ctx, "", baseRef) {
		baseRef = "refs/heads/" + base
		if !git.RefExists(ctx, "", baseRef) {
			return "", "", fmt.Errorf("base branch %q not found locally; fetch it from %q or use --base", base, remote)
		}
	}
	headRef := "refs/heads/" + branch
	if !git.RefExists(ctx, "", headRef) {
		return "", "", fmt.Errorf("head branch %q not found locally", branch)
	}

	commits, err := git.CommitsBetween(ctx, "", baseRef, headRef)
	if err != nil {
		return "", "", fmt.Errorf("reading commits: %w", err)
	}
	switch len(commits) {
	case 0:
		return "", "", fmt.Errorf("no commits on %q that are not on %q", branch, base)
	case 1:
		return commits[0].Subject, commits[0].Body, nil
	}

	subjects := make([]string, len(commits))
	for i, c := range commits {
		subjects[i] = "- " + c.Subject
	}
	return strings.NewReplacer("-", " ", "_", " ").Replace(branch), strings.Join(subjects, "\n"), nil
}

func splitPRHead(head string) (owner, branch string, err error) {
	owner, branch, qualified := strings.Cut(head, ":")
	if !qualified {
		return "", head, nil
	}
	if owner == "" || branch == "" {
		return "", "", fmt.Errorf("invalid qualified head %q, expected OWNER:BRANCH", head)
	}
	return owner, branch, nil
}

// headForPushRemote prefixes a bare branch head with the push remote's owner when
// that owner differs from the target's and the forge accepts OWNER:BRANCH heads.
func headForPushRemote(ctx context.Context, remote, owner, head string, supportsQualifiedHeads bool) (string, error) {
	if !supportsQualifiedHeads {
		return head, nil
	}
	headOwner, _, err := splitPRHead(head)
	if err != nil || headOwner != "" {
		return head, err
	}
	_, pushOwner, _, err := resolve.PushRemoteRepo(ctx, remote)
	if err != nil || strings.EqualFold(pushOwner, owner) {
		return head, nil
	}
	return pushOwner + ":" + head, nil
}

// requireRemote fails when the repository has no remote called name.
func requireRemote(ctx context.Context, name string) error {
	remotes, err := git.Remotes(ctx, "")
	if err != nil {
		return fmt.Errorf("listing remotes: %w", err)
	}
	if !slices.Contains(remotes, name) {
		return fmt.Errorf("no remote named %q", name)
	}
	return nil
}

func validatePushRemote(ctx context.Context, remote, domain, owner, repo, headOwner, branch string, supportsQualifiedHeads bool) error {
	pushDomain, pushOwner, pushRepo, err := resolve.PushRemoteRepo(ctx, remote)
	if err != nil {
		// Local-path remotes cannot be mapped to a forge repository, but Git can
		// still push to them. Let the push itself determine whether they work.
		return nil
	}

	if !strings.EqualFold(pushDomain, domain) {
		return fmt.Errorf("push remote %q points to %s/%s/%s, not %s/%s/%s", remote, pushDomain, pushOwner, pushRepo, domain, owner, repo)
	}
	if headOwner != "" {
		if !strings.EqualFold(headOwner, pushOwner) {
			return fmt.Errorf("head owner %q does not match push remote %q owner %q", headOwner, remote, pushOwner)
		}
		if strings.EqualFold(headOwner, owner) && !strings.EqualFold(pushRepo, repo) {
			return fmt.Errorf("push remote %q repository %q does not match target repository %q", remote, pushRepo, repo)
		}
		return nil
	}
	if !strings.EqualFold(pushOwner, owner) {
		if !supportsQualifiedHeads {
			return fmt.Errorf("push remote %q belongs to %q; fork pushes are not supported by this forge", remote, pushOwner)
		}
		return fmt.Errorf("push remote %q belongs to %q; use --head %s:%s for a fork pull request", remote, pushOwner, pushOwner, branch)
	}
	if !strings.EqualFold(pushRepo, repo) {
		return fmt.Errorf("push remote %q repository %q does not match target repository %q", remote, pushRepo, repo)
	}
	return nil
}

func prCloseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "close <number>",
		Short: "Close a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid PR number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			if err := forge.PullRequests().Close(cmd.Context(), owner, repoName, number); err != nil {
				return fmt.Errorf("closing PR #%d: %w", number, err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Closed #%d\n", number)
			return nil
		},
	}
}

func prReopenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reopen <number>",
		Short: "Reopen a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid PR number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			if err := forge.PullRequests().Reopen(cmd.Context(), owner, repoName, number); err != nil {
				return fmt.Errorf("reopening PR #%d: %w", number, err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Reopened #%d\n", number)
			return nil
		},
	}
}

func prEditCmd() *cobra.Command {
	var (
		flagTitle     string
		flagBody      string
		flagBase      string
		flagReviewers []string
		flagAssignees []string
		flagLabels    []string
	)

	cmd := &cobra.Command{
		Use:   "edit <number>",
		Short: "Edit a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid PR number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.UpdatePROpts{}
			if cmd.Flags().Changed("title") {
				opts.Title = &flagTitle
			}
			if cmd.Flags().Changed("body") {
				opts.Body = &flagBody
			}
			if cmd.Flags().Changed("base") {
				opts.Base = &flagBase
			}
			if cmd.Flags().Changed("reviewer") {
				opts.Reviewers = flagReviewers
			}
			if cmd.Flags().Changed("assignee") {
				opts.Assignees = flagAssignees
			}
			if cmd.Flags().Changed("label") || cmd.Flags().Changed("labels") {
				opts.Labels = flagLabels
			}

			pr, err := forge.PullRequests().Update(cmd.Context(), owner, repoName, number, opts)
			if err != nil {
				return fmt.Errorf("updating PR #%d: %w", number, err)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(pr)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", pr.HTMLURL)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagTitle, "title", "t", "", "Set the title")
	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "Set the body")
	cmd.Flags().StringVarP(&flagBase, "base", "B", "", "Set the base branch")
	cmd.Flags().StringSliceVarP(&flagReviewers, "reviewer", "r", nil, "Set reviewers")
	cmd.Flags().StringSliceVarP(&flagAssignees, "assignee", "a", nil, "Set assignees")
	cmd.Flags().StringSliceVarP(&flagLabels, "label", "l", nil, "Set labels")
	cmd.Flags().StringSliceVar(&flagLabels, "labels", nil, "Set labels")
	_ = cmd.Flags().MarkHidden("labels")
	return cmd
}

func prMergeCmd() *cobra.Command {
	var (
		flagMethod  string
		flagTitle   string
		flagMessage string
		flagDelete  bool
	)

	cmd := &cobra.Command{
		Use:   "merge <number>",
		Short: "Merge a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid PR number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.MergePROpts{
				Method:  flagMethod,
				Title:   flagTitle,
				Message: flagMessage,
				Delete:  flagDelete,
			}

			if err := forge.PullRequests().Merge(cmd.Context(), owner, repoName, number, opts); err != nil {
				return fmt.Errorf("merging PR #%d: %w", number, err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Merged #%d\n", number)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagMethod, "method", "m", "", "Merge method: merge, squash, rebase")
	cmd.Flags().StringVar(&flagTitle, "commit-title", "", "Commit title")
	cmd.Flags().StringVar(&flagMessage, "commit-message", "", "Commit message")
	cmd.Flags().BoolVarP(&flagDelete, "delete-branch", "d", false, "Delete branch after merge")
	return cmd
}

func prDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff <number>",
		Short: "Show the diff of a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid PR number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			diff, err := forge.PullRequests().Diff(cmd.Context(), owner, repoName, number)
			if err != nil {
				return fmt.Errorf("getting diff for PR #%d: %w", number, err)
			}

			_, _ = fmt.Fprint(os.Stdout, diff)
			return nil
		},
	}
}

func prCommentCmd() *cobra.Command {
	var flagBody string

	cmd := &cobra.Command{
		Use:   "comment <number>",
		Short: "Add a comment to a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid PR number: %s", args[0])
			}

			if flagBody == "" {
				return fmt.Errorf("--body is required")
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			comment, err := forge.PullRequests().CreateComment(cmd.Context(), owner, repoName, number, flagBody)
			if err != nil {
				return err
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(comment)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", comment.HTMLURL)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "Comment body")
	return cmd
}

func prCheckoutCmd() *cobra.Command {
	var (
		flagRemoteName string
		flagBranch     string
		flagDetach     bool
		flagForce      bool
	)

	cmd := &cobra.Command{
		Use:   "checkout <number-or-url>",
		Short: "Check out a pull request locally",
		Long: `Check out a pull request's head branch locally.

If the PR is from a fork, the fork repository is added as a remote
(named after the fork owner by default), and the branch is fetched
and checked out with upstream tracking configured.

For same-repo PRs, the branch is fetched and checked out.

The argument can be a PR number or a full URL:
  forge pr checkout 123
  forge pr checkout https://github.com/owner/repo/pull/123`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var (
				forge           forges.Forge
				owner, repoName string
				domain          string
				number          int
				err             error
			)

			// Try parsing as a number first
			if n, parseErr := strconv.Atoi(args[0]); parseErr == nil {
				number = n
				forge, owner, repoName, domain, err = resolve.Repo(flagRepo, flagForgeType)
				if err != nil {
					return err
				}
			} else {
				// Try parsing as a URL
				var ref *forges.ResourceRef
				forge, domain, ref, err = resolve.ResourceFromURL(args[0])
				if err != nil {
					return fmt.Errorf("invalid PR number or URL %q: %w", args[0], err)
				}
				if ref.Type != forges.ResourceTypePR {
					return fmt.Errorf("URL does not point to a pull request: %s", args[0])
				}
				owner, repoName, number = ref.Owner, ref.Repo, ref.Number
			}

			ctx := cmd.Context()

			pr, err := forge.PullRequests().Get(ctx, owner, repoName, number)
			if err != nil {
				return fmt.Errorf("getting PR #%d: %w", number, err)
			}

			// remoteRef is usually the PR's head branch name, but Gitea/Forgejo
			// report a refs/pull/<n>/head ref when there is no head branch
			// (AGit-flow PRs, or PRs whose branch was deleted). Such a ref only
			// lives on the base repo.
			remoteRef := pr.Head.Ref

			// localBranch is what we'll name the local branch (defaults to the
			// head branch name, or pr-<number> when only a pull ref is known).
			localBranch := flagBranch
			if localBranch == "" {
				localBranch = defaultLocalBranch(pr)
			}

			// A pull ref isn't present on the fork remote, only on origin, so
			// route it through the same-repo path even for fork PRs.
			if pr.Head.Fork != nil && !isFullRef(remoteRef) {
				err = checkoutForkPR(ctx, domain, pr, remoteRef, localBranch, flagRemoteName, flagDetach, flagForce)
			} else {
				err = checkoutSameRepoPR(ctx, remoteRef, localBranch, flagDetach, flagForce)
			}
			if err != nil {
				return err
			}

			// Cache the PR number for the branch only after a successful
			// checkout, so a failed checkout doesn't leave a stale entry.
			if !flagDetach {
				_ = git.SetPRNumber(ctx, "", localBranch, number, prRepoKey(domain, owner, repoName))
				if pr.Base.Ref != "" {
					_ = git.SetBaseBranch(ctx, "", localBranch, pr.Base.Ref)
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&flagRemoteName, "remote-name", "", "Name for fork remote (default: fork owner)")
	cmd.Flags().StringVarP(&flagBranch, "branch", "b", "", "Local branch name (default: same as remote)")
	cmd.Flags().BoolVar(&flagDetach, "detach", false, "Checkout in detached HEAD mode")
	cmd.Flags().BoolVarP(&flagForce, "force", "f", false, "Reset the local branch to the remote state even if it has diverged")
	return cmd
}

func checkoutForkPR(ctx context.Context, domain string, pr *forges.PullRequest, remoteRef, localBranch, flagRemoteName string, detach, force bool) error {
	fork := pr.Head.Fork
	remoteName := flagRemoteName
	if remoteName == "" {
		remoteName = fork.Owner
	}
	if remoteName == "" {
		remoteName = "fork"
	}

	url := cloneURL(domain, fork.CloneURL, fork.SSHURL)
	if url == "" {
		return fmt.Errorf("no clone URL available for fork repository")
	}

	remoteName, err := ensureRemote(ctx, remoteName, url)
	if err != nil {
		return err
	}

	return gitCheckout(ctx, remoteName, remoteRef, localBranch, detach, force)
}

func checkoutSameRepoPR(ctx context.Context, remoteRef, localBranch string, detach, force bool) error {
	return gitCheckout(ctx, resolve.RemoteName(), remoteRef, localBranch, detach, force)
}

func ensureRemote(ctx context.Context, preferredName, cloneURL string) (string, error) {
	remotes, err := exec.CommandContext(ctx, "git", "remote", "-v").Output()
	if err == nil {
		for _, line := range strings.Split(string(remotes), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && remoteMatches(fields[1], cloneURL) {
				return fields[0], nil
			}
		}
	}

	existingURL, err := exec.CommandContext(ctx, "git", "remote", "get-url", preferredName).Output()
	if err != nil {
		addCmd := exec.CommandContext(ctx, "git", "remote", "add", "--", preferredName, cloneURL)
		addCmd.Stdout = os.Stdout
		addCmd.Stderr = os.Stderr
		if err := addCmd.Run(); err != nil {
			return "", fmt.Errorf("adding remote %s: %w", preferredName, err)
		}
		return preferredName, nil
	}

	if remoteMatches(strings.TrimSpace(string(existingURL)), cloneURL) {
		return preferredName, nil
	}

	return "", fmt.Errorf("remote %q already exists with a different URL; use --remote-name to specify a different name", preferredName)
}

// remoteMatches reports whether existingURL points to the same repo as wantURL.
// It first checks for an exact match, then falls back to comparing domain/owner/repo
// so that SSH and HTTPS URLs for the same repository are treated as equivalent.
// Case is ignored because the API returns the canonical spelling of a name while
// a remote keeps whatever was typed.
func remoteMatches(existingURL, wantURL string) bool {
	if existingURL == wantURL {
		return true
	}
	wantDomain, wantOwner, wantRepo, err := resolve.ParseRemoteURL(wantURL)
	if err != nil {
		return false
	}
	domain, owner, repo, err := resolve.ParseRemoteURL(existingURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(domain, wantDomain) &&
		strings.EqualFold(owner, wantOwner) &&
		strings.EqualFold(repo, wantRepo)
}

// isFullRef reports whether ref is a fully-qualified git ref (e.g.
// refs/pull/<n>/head) rather than a bare branch name.
func isFullRef(ref string) bool {
	return strings.HasPrefix(ref, "refs/")
}

// defaultLocalBranch picks the local branch name for a checked-out PR. It uses
// the head branch name when available, but falls back to pr-<number> when only
// a pull ref is known (Gitea/Forgejo PRs with no head branch, e.g. AGit flow).
func defaultLocalBranch(pr *forges.PullRequest) string {
	if isFullRef(pr.Head.Ref) {
		return fmt.Sprintf("pr-%d", pr.Number)
	}
	return pr.Head.Ref
}

func gitCheckout(ctx context.Context, remote, remoteRef, localBranch string, detach, force bool) error {
	// A bare branch name needs the refs/heads/ prefix; a full ref (e.g.
	// refs/pull/<n>/head) is fetched as-is. The remote-tracking ref is named
	// after localBranch so a pull ref doesn't leak into refs/remotes/.
	src := remoteRef
	if !isFullRef(src) {
		src = "refs/heads/" + src
	}
	refspec := fmt.Sprintf("+%s:refs/remotes/%s/%s", src, remote, localBranch)
	fetchCmd := exec.CommandContext(ctx, "git", "fetch", "--", remote, refspec)
	fetchCmd.Stdout = os.Stdout
	fetchCmd.Stderr = os.Stderr
	if err := fetchCmd.Run(); err != nil {
		return fmt.Errorf("fetching %s/%s: %w", remote, remoteRef, err)
	}

	ref := remote + "/" + localBranch

	if detach {
		cmd := exec.CommandContext(ctx, "git", "checkout", "--detach", ref)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}

	// Try creating a new branch
	if exec.CommandContext(ctx, "git", "checkout", "-b", localBranch, ref).Run() == nil {
		return nil
	}

	// Branch exists - switch to it and try to fast-forward
	cmd := exec.CommandContext(ctx, "git", "checkout", localBranch)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("checking out %s: %w", localBranch, err)
	}

	if exec.CommandContext(ctx, "git", "merge", "--ff-only", ref).Run() == nil {
		return nil
	}

	if !force {
		return fmt.Errorf("local branch %q has diverged from %s; use --force to reset it", localBranch, ref)
	}

	_, _ = fmt.Fprintf(os.Stderr, "warning: resetting %q to %s (local commits will be lost)\n", localBranch, ref)
	resetCmd := exec.CommandContext(ctx, "git", "reset", "--hard", ref)
	resetCmd.Stdout = os.Stdout
	resetCmd.Stderr = os.Stderr
	return resetCmd.Run()
}

// prRepoKey identifies a repository for the cached PR number, matched without
// regard to case like the other remote comparisons.
func prRepoKey(domain, owner, repo string) string {
	return strings.ToLower(domain + "/" + owner + "/" + repo)
}

// cachedPRIsFor reports whether a cached PR number was recorded for the given
// repository. A number cached before the repository was recorded can't be
// checked, so it is not trusted and the caller looks the PR up again.
func cachedPRIsFor(cached git.CachedPR, domain, owner, repo string) bool {
	want := prRepoKey(domain, owner, repo)
	switch {
	case cached.Repo != "":
		return strings.EqualFold(cached.Repo, want)
	case cached.Remote != "":
		// A gh refs/pull ref names no repository, so use the one the branch's
		// remote points at.
		d, o, r, err := resolve.FetchRemoteRepo(cached.Remote)
		return err == nil && prRepoKey(d, o, r) == want
	}
	return false
}

func findPRForCurrentBranch(ctx context.Context, f forges.Forge, domain, owner, repo string) (int, error) {
	localBranch, err := git.CurrentBranch(ctx, "")
	if err != nil {
		return 0, fmt.Errorf("%w (not in a git repository?)", err)
	}
	if localBranch == "" {
		return 0, fmt.Errorf("not on a branch (detached HEAD state)")
	}

	// Reuse the cached number only when it was cached for this repository.
	if cached, err := git.GetCachedPR(ctx, "", localBranch); err == nil && cachedPRIsFor(cached, domain, owner, repo) {
		return cached.Number, nil
	}

	// If that yields nothing, fall back to API query. This API call is really
	// slow for Gitea since the Head filter is not actually implemented.
	//
	// This path assumes the local branch name matches the PR's remote head ref.
	// That breaks if the branch was checked out under a different name (e.g.
	// 'pr checkout 42 --branch myfork'), since the filter below compares against
	// localBranch. Such checkouts rely on the cache above being intact; there's
	// no way to recover the real head ref here once the cache is gone.
	headOwner := owner
	if remoteOwner, err := resolve.OwnerForBranch(ctx, localBranch); err == nil {
		headOwner = remoteOwner
	}

	// TODO: Limit 100 with no pagination means repos with >100 PRs may miss
	// the match on a fresh checkout (cache hides this in normal use).
	prs, err := f.PullRequests().List(ctx, owner, repo, forges.ListPROpts{
		Head:  headOwner + ":" + localBranch,
		State: "all",
		Limit: 100,
	})
	if err != nil {
		return 0, fmt.Errorf("listing PRs for branch %q: %w", localBranch, err)
	}

	// Need to filter the results again for owner:branch since the API results
	// don't respect the filter in case of Gitea.
	var matching []forges.PullRequest
	for _, pr := range prs {
		prHeadOwner := owner
		if pr.Head.Fork != nil {
			prHeadOwner = pr.Head.Fork.Owner
		}
		if pr.Head.Ref == localBranch && prHeadOwner == headOwner {
			matching = append(matching, pr)
		}
	}

	if len(matching) < 1 {
		return 0, fmt.Errorf("no pull request found for branch %q", localBranch)
	}

	// Prefer open PRs over closed/merged ones (a branch may be reused)
	for _, pr := range matching {
		if pr.State == "open" {
			// Store the PR number into local git config so that the next 'forge
			// pr view' call is a lot faster.
			_ = git.SetPRNumber(ctx, "", localBranch, pr.Number, prRepoKey(domain, owner, repo))
			return pr.Number, nil
		}
	}

	// No open PR, return the first match (closed/merged) but don't cache it
	return matching[0].Number, nil
}
