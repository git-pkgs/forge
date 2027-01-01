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

const (
	maxTitleLength    = 60
	truncatedTitleLen = 57
	defaultIssueLimit = 30
)

var issueCmd = &cobra.Command{
	Use:   "issue",
	Short: "Manage issues",
}

func init() {
	rootCmd.AddCommand(issueCmd)
	issueCmd.AddCommand(issueViewCmd())
	issueCmd.AddCommand(issueListCmd())
	issueCmd.AddCommand(issueCreateCmd())
	issueCmd.AddCommand(issueCloseCmd())
	issueCmd.AddCommand(issueReopenCmd())
	issueCmd.AddCommand(issueEditCmd())
	issueCmd.AddCommand(issueDeleteCmd())
	issueCmd.AddCommand(issueCommentCmd())
	issueCmd.AddCommand(issueReactionsCmd())
	issueCmd.AddCommand(issueReactCmd())
	issueCmd.AddCommand(issueMoveCmd())
}

func issueViewCmd() *cobra.Command {
	var (
		flagComments bool
		flagWeb      bool
	)

	cmd := &cobra.Command{
		Use:   "view <number>",
		Short: "View an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}

			forge, owner, repoName, domain, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			issue, err := forge.Issues().Get(cmd.Context(), owner, repoName, number)
			if err != nil {
				return fmt.Errorf("getting issue #%d: %w", number, err)
			}

			if flagWeb {
				return openBrowser(issue.HTMLURL, domain)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(issue)
			}

			_, _ = fmt.Fprintf(os.Stdout, "#%d %s\n", issue.Number, output.Sanitize(issue.Title))
			_, _ = fmt.Fprintf(os.Stdout, "State:   %s\n", issue.State)
			_, _ = fmt.Fprintf(os.Stdout, "Author:  %s\n", output.Sanitize(issue.Author.Login))

			if len(issue.Assignees) > 0 {
				names := make([]string, len(issue.Assignees))
				for i, a := range issue.Assignees {
					names[i] = output.Sanitize(a.Login)
				}
				_, _ = fmt.Fprintf(os.Stdout, "Assign:  %s\n", strings.Join(names, ", "))
			}

			if len(issue.Labels) > 0 {
				names := make([]string, len(issue.Labels))
				for i, l := range issue.Labels {
					names[i] = output.Sanitize(l.Name)
				}
				_, _ = fmt.Fprintf(os.Stdout, "Labels:  %s\n", strings.Join(names, ", "))
			}

			if issue.Milestone != nil {
				_, _ = fmt.Fprintf(os.Stdout, "Mile:    %s\n", output.Sanitize(issue.Milestone.Title))
			}

			if issue.Body != "" {
				_, _ = fmt.Fprintln(os.Stdout)
				_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(issue.Body))
			}

			if flagComments {
				comments, err := forge.Issues().ListComments(cmd.Context(), owner, repoName, number)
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
	return cmd
}

func issueListCmd() *cobra.Command {
	var allRemotes bool
	var (
		flagState    string
		flagAssignee string
		flagAuthor   string
		flagLabels   []string
		flagLimit    int
		flagSort     string
		flagOrder    string
		flagWeb      bool
	)

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List issues",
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
				return openBrowser(forge.Issues().ListURL(repo.HTMLURL), domain)
			}

			opts := forges.ListIssueOpts{
				State:    flagState,
				Assignee: flagAssignee,
				Author:   flagAuthor,
				Labels:   flagLabels,
				Sort:     flagSort,
				Order:    flagOrder,
				Limit:    flagLimit,
			}

			fetch := func(forge forges.Forge, owner, repoName string) ([]forges.Issue, error) {
				entries, err := forge.Issues().List(cmd.Context(), owner, repoName, opts)
				if err != nil {
					return nil, fmt.Errorf("listing issues: %w", err)
				}
				return entries, nil
			}
			return runList(cmd, allRemotes, fetch, listFormat[forges.Issue]{
				headers: []string{"#", "TITLE", "AUTHOR", "LABELS", "UPDATED"},
				plain:   func(iss forges.Issue) string { return fmt.Sprintf("%d\t%s", iss.Number, output.Sanitize(iss.Title)) },
				columns: func(iss forges.Issue) []string {
					labels := make([]string, len(iss.Labels))
					for j, l := range iss.Labels {
						labels[j] = output.Sanitize(l.Name)
					}
					title := output.Sanitize(iss.Title)
					if len(title) > maxTitleLength {
						title = title[:truncatedTitleLen] + "..."
					}
					return []string{
						strconv.Itoa(iss.Number),
						title,
						output.Sanitize(iss.Author.Login),
						strings.Join(labels, ", "),
						iss.UpdatedAt.Format("2006-01-02"),
					}
				},
				sourced: func(source listSource, iss forges.Issue) any {
					return struct {
						listSource
						forges.Issue
					}{source, iss}
				},
			})
		},
	}

	cmd.Flags().StringVarP(&flagState, "state", "s", "open", "Filter by state: open, closed, all")
	cmd.Flags().StringVarP(&flagAssignee, "assignee", "a", "", "Filter by assignee")
	cmd.Flags().StringVarP(&flagAuthor, "author", "A", "", "Filter by author")
	cmd.Flags().StringSliceVarP(&flagLabels, "label", "l", nil, "Filter by label")
	cmd.Flags().StringSliceVar(&flagLabels, "labels", nil, "Filter by label")
	_ = cmd.Flags().MarkHidden("labels")
	cmd.Flags().IntVarP(&flagLimit, "limit", "L", defaultIssueLimit, "Maximum number of issues")
	cmd.Flags().StringVar(&flagSort, "sort", "", "Sort by: created, updated, comments")
	cmd.Flags().StringVar(&flagOrder, "order", "", "Sort order: asc, desc")
	cmd.Flags().BoolVarP(&flagWeb, "web", "w", false, "Open in browser")
	addAllRemotesFlag(cmd, &allRemotes)
	return cmd
}

func issueCreateCmd() *cobra.Command {
	var (
		flagTitle     string
		flagBody      string
		flagAssignees []string
		flagLabels    []string
		flagMilestone string
	)

	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"new"},
		Short:   "Create a new issue",
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagTitle == "" {
				return fmt.Errorf("--title is required")
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.CreateIssueOpts{
				Title:     flagTitle,
				Body:      flagBody,
				Assignees: flagAssignees,
				Labels:    flagLabels,
				Milestone: flagMilestone,
			}

			issue, err := forge.Issues().Create(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return fmt.Errorf("creating issue: %w", err)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(issue)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", issue.HTMLURL)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagTitle, "title", "t", "", "Issue title")
	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "Issue body")
	cmd.Flags().StringSliceVarP(&flagAssignees, "assignee", "a", nil, "Assign to a user")
	cmd.Flags().StringSliceVarP(&flagLabels, "label", "l", nil, "Add a label")
	cmd.Flags().StringSliceVar(&flagLabels, "labels", nil, "Add a label")
	_ = cmd.Flags().MarkHidden("labels")
	cmd.Flags().StringVarP(&flagMilestone, "milestone", "m", "", "Assign to a milestone")
	return cmd
}

func issueCloseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "close <number>",
		Short: "Close an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			if err := forge.Issues().Close(cmd.Context(), owner, repoName, number); err != nil {
				return fmt.Errorf("closing issue #%d: %w", number, err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Closed #%d\n", number)
			return nil
		},
	}
}

func issueReopenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reopen <number>",
		Short: "Reopen an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			if err := forge.Issues().Reopen(cmd.Context(), owner, repoName, number); err != nil {
				return fmt.Errorf("reopening issue #%d: %w", number, err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Reopened #%d\n", number)
			return nil
		},
	}
}

func issueEditCmd() *cobra.Command {
	var (
		flagTitle     string
		flagBody      string
		flagAssignees []string
		flagLabels    []string
		flagMilestone string
	)

	cmd := &cobra.Command{
		Use:   "edit <number>",
		Short: "Edit an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.UpdateIssueOpts{}
			if cmd.Flags().Changed("title") {
				opts.Title = &flagTitle
			}
			if cmd.Flags().Changed("body") {
				opts.Body = &flagBody
			}
			if cmd.Flags().Changed("assignee") {
				opts.Assignees = flagAssignees
			}
			if cmd.Flags().Changed("label") || cmd.Flags().Changed("labels") {
				opts.Labels = flagLabels
			}
			if cmd.Flags().Changed("milestone") {
				opts.Milestone = &flagMilestone
			}

			issue, err := forge.Issues().Update(cmd.Context(), owner, repoName, number, opts)
			if err != nil {
				return fmt.Errorf("updating issue #%d: %w", number, err)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(issue)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s\n", issue.HTMLURL)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagTitle, "title", "t", "", "Set the title")
	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "Set the body")
	cmd.Flags().StringSliceVarP(&flagAssignees, "assignee", "a", nil, "Set assignees")
	cmd.Flags().StringSliceVarP(&flagLabels, "label", "l", nil, "Set labels")
	cmd.Flags().StringSliceVar(&flagLabels, "labels", nil, "Set labels")
	_ = cmd.Flags().MarkHidden("labels")
	cmd.Flags().StringVarP(&flagMilestone, "milestone", "m", "", "Set the milestone")
	return cmd
}

func issueDeleteCmd() *cobra.Command {
	var flagYes bool

	cmd := &cobra.Command{
		Use:   "delete <number>",
		Short: "Delete an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			if !flagYes {
				if err := confirm(fmt.Sprintf("Delete issue #%d in %s? [y/N] ", number, repoDisplayName(owner, repoName))); err != nil {
					return err
				}
			}

			if err := forge.Issues().Delete(cmd.Context(), owner, repoName, number); err != nil {
				return fmt.Errorf("deleting issue #%d: %w", number, err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Deleted #%d\n", number)
			return nil
		},
	}

	cmd.Flags().BoolVarP(&flagYes, "yes", "y", false, "Skip confirmation")
	return cmd
}

func issueCommentCmd() *cobra.Command {
	var flagBody string

	cmd := &cobra.Command{
		Use:   "comment <number>",
		Short: "Add a comment to an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid issue number: %s", args[0])
			}

			if flagBody == "" {
				return fmt.Errorf("--body is required")
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			comment, err := forge.Issues().CreateComment(cmd.Context(), owner, repoName, number, flagBody)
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
