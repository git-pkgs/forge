package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/spf13/cobra"
)

type remoteStatus struct {
	Remote   string `json:"remote"`
	Branch   string `json:"branch"`
	LocalRef string `json:"local_ref"`
	Ahead    *int   `json:"ahead"`
	Behind   *int   `json:"behind"`
	Missing  bool   `json:"missing"`
}

func remoteStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Compare the current branch with each remote",
		Long: `Show how many commits the current branch is ahead of and behind the
same branch on each remote. This uses local remote-tracking refs without
fetching. Run 'git fetch --all --prune' first to refresh them.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			branch, err := git.CurrentBranch(ctx, "")
			if err != nil {
				return err
			}
			if branch == "" {
				return fmt.Errorf("cannot compare remotes with a detached HEAD")
			}
			// Pin the named branch once, even if HEAD moves between remotes.
			tip, err := git.RefOID(ctx, "", "refs/heads/"+branch)
			if err != nil {
				return err
			}
			if tip == "" {
				return fmt.Errorf("branch %q has no commits", branch)
			}

			remotes, err := git.Remotes(ctx, "")
			if err != nil {
				return err
			}
			statuses := make([]remoteStatus, 0, len(remotes))
			for _, remote := range remotes {
				ref := "refs/remotes/" + remote + "/" + branch
				target, err := git.RefOID(ctx, "", ref)
				if err != nil {
					return err
				}
				s := remoteStatus{Remote: remote, Branch: branch, LocalRef: ref, Missing: target == ""}
				if !s.Missing {
					ahead, behind, err := git.AheadBehind(ctx, "", tip, target)
					if err != nil {
						return err
					}
					s.Ahead, s.Behind = &ahead, &behind
				}
				statuses = append(statuses, s)
			}
			return printRemoteStatus(statuses)
		},
	}
}

func printRemoteStatus(statuses []remoteStatus) error {
	p := printer()
	if p.Format == output.JSON {
		return p.PrintJSON(statuses)
	}

	if p.Format == output.Plain {
		lines := make([]string, len(statuses))
		for i, s := range statuses {
			lines[i] = strings.Join(s.row(), "\t")
		}
		p.PrintPlain(lines)
		return nil
	}

	headers := []string{"REMOTE", "BRANCH", "AHEAD", "BEHIND", "SOURCE"}
	rows := make([][]string, len(statuses))
	for i, s := range statuses {
		rows[i] = s.row()
	}
	p.PrintTable(headers, rows)
	return nil
}

func (s remoteStatus) row() []string {
	ahead, behind, source := "-", "-", "missing local ref"
	if !s.Missing {
		ahead, behind = strconv.Itoa(*s.Ahead), strconv.Itoa(*s.Behind)
		source = "local tracking ref"
	}
	return []string{output.Sanitize(s.Remote), output.Sanitize(s.Branch), ahead, behind, source}
}
