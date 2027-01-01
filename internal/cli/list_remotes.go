package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

type listSource struct {
	Remote     string `json:"remote"`
	Repository string `json:"repository"`
}

// Each command supplies its existing row formats. Only multi-remote JSON
// needs a wrapper: ordinary list output keeps the service's original slice.
type listFormat[T any] struct {
	headers []string
	columns func(T) []string
	plain   func(T) string
	sourced func(listSource, T) any
}

func runList[T any](cmd *cobra.Command, all bool, fetch func(forges.Forge, string, string) ([]T, error), format listFormat[T]) error {
	p := printer()
	var rows [][]string
	var lines []string
	var single []T
	combined := make([]any, 0)
	succeeded := false
	err := listRepositories(cmd, all, func(f forges.Forge, owner, repo string, source listSource) error {
		entries, err := fetch(f, owner, repo)
		if err != nil {
			return err
		}
		succeeded = true
		if p.Format == output.JSON && !all {
			single = entries
			return nil
		}
		for _, entry := range entries {
			switch p.Format {
			case output.JSON:
				combined = append(combined, format.sourced(source, entry))
			case output.Plain:
				line := format.plain(entry)
				if all {
					line = output.Sanitize(source.Remote) + "\t" + line
				}
				lines = append(lines, line)
			default:
				row := format.columns(entry)
				if all {
					row = append([]string{output.Sanitize(source.Remote)}, row...)
				}
				rows = append(rows, row)
			}
		}
		return nil
	})
	if !succeeded {
		return err
	}
	switch p.Format {
	case output.JSON:
		if !all {
			return p.PrintJSON(single)
		}
		return errors.Join(err, p.PrintJSON(combined))
	case output.Plain:
		p.PrintPlain(lines)
	default:
		if all {
			format.headers = append([]string{"REMOTE"}, format.headers...)
		}
		p.PrintTable(format.headers, rows)
	}
	return err
}

func addAllRemotesFlag(cmd *cobra.Command, all *bool) {
	cmd.Flags().BoolVar(all, "all-remotes", false, "List from every distinct git remote repository (limit per repository)")
}

// Keep single-repository output unchanged. In multi-remote mode, collect
// failures so callers can print successful rows before returning the error.
func listRepositories(cmd *cobra.Command, all bool, visit func(forges.Forge, string, string, listSource) error) error {
	if !all {
		f, owner, repo, _, err := resolve.Repo(flagRepo, flagForgeType)
		if err != nil {
			return err
		}
		return visit(f, owner, repo, listSource{})
	}
	if web, _ := cmd.Flags().GetBool("web"); web {
		return fmt.Errorf("--all-remotes cannot be combined with --web")
	}
	for _, flag := range []string{"repo", "remote", "host"} {
		if cmd.Flags().Changed(flag) {
			return fmt.Errorf("--all-remotes cannot be combined with --%s", flag)
		}
	}
	remotes, err := git.Remotes(cmd.Context(), "")
	if err != nil {
		return err
	}
	if len(remotes) == 0 {
		return fmt.Errorf("no git remotes configured")
	}
	seen := make(map[string]bool)
	var failures []error
	for _, name := range remotes {
		if err := cmd.Context().Err(); err != nil {
			failures = append(failures, err)
			break
		}
		f, owner, repo, domain, err := resolve.RepoForRemote(name, flagForgeType)
		if err == nil {
			repository := domain + "/" + repoDisplayName(owner, repo)
			key := strings.ToLower(repository)
			if seen[key] {
				continue
			}
			seen[key] = true
			err = visit(f, owner, repo, listSource{Remote: name, Repository: repository})
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("remote %q: %w", name, err))
		}
	}
	return errors.Join(failures...)
}
