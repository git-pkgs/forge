package cli

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/git"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/git-pkgs/forge/radicle"
	"github.com/spf13/cobra"
)

type remoteURLPair struct {
	name string
	url  string
}

type remoteListEntry struct {
	Remote      string `json:"remote"`
	ForgeType   string `json:"forge_type"`
	Host        string `json:"host"`
	Repository  string `json:"repository"`
	Default     bool   `json:"default"`
	Credentials bool   `json:"credentials"`
}

func remoteListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List Git remotes with their forge, host and credentials",
		Long: `Show the forge type, host and repository for each configured Git remote,
mark the remote forge commands use by default, and report whether credentials
are configured for each host.

Forge types come from --forge-type, the config type setting, or built-in public
hosts without probing servers. Credentials checks environment variables and
config (including token-cmd presence without running it). Remote URLs and token
values are never printed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			remotes, err := git.Remotes(ctx, "")
			if err != nil {
				return err
			}

			pairs := make([]remoteURLPair, 0, len(remotes))
			for _, name := range remotes {
				rawURL, err := remoteListFetchURL(ctx, name)
				if err != nil {
					return err
				}
				pairs = append(pairs, remoteURLPair{name: name, url: rawURL})
			}

			defaultName := defaultRemoteListName(cfg, pairs)
			entries := make([]remoteListEntry, 0, len(pairs))
			for _, p := range pairs {
				entries = append(entries, buildRemoteListEntry(p.name, p.url, cfg, p.name == defaultName))
			}
			return printRemoteList(entries)
		},
	}
}

func remoteListFetchURL(ctx context.Context, name string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "remote", "get-url", name).Output()
	if err != nil {
		return "", fmt.Errorf("reading remote %q URL: %w", name, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func defaultRemoteListName(cfg *config.Config, pairs []remoteURLPair) string {
	defName := "origin"
	chosen := false
	if cfg != nil && cfg.Default.Remote != "" {
		defName = cfg.Default.Remote
		chosen = true
	}
	if flagRemote != "" {
		defName = flagRemote
		chosen = true
	}
	if chosen {
		return defName
	}
	for _, p := range pairs {
		if p.name == "origin" {
			return defName
		}
	}
	for _, p := range pairs {
		if p.name == "rad" && strings.HasPrefix(strings.TrimSpace(p.url), radicle.RemoteScheme) {
			return "rad"
		}
	}
	return defName
}

func buildRemoteListEntry(name, rawURL string, cfg *config.Config, isDefault bool) remoteListEntry {
	entry := remoteListEntry{
		Remote:    name,
		ForgeType: string(forges.Unknown),
		Default:   isDefault,
	}

	trimmed := strings.TrimSpace(rawURL)
	if strings.HasPrefix(trimmed, radicle.RemoteScheme) {
		entry.ForgeType = string(forges.Radicle)
		if rid, err := radicle.ParseRemoteURL(trimmed); err == nil {
			entry.Repository = rid
		}
		return entry
	}

	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "../") || strings.HasPrefix(strings.ToLower(trimmed), "file:") {
		return entry
	}
	if domain, _, _, err := forges.ParseRepoURL(trimmed); err != nil || domain == "" {
		return entry
	}

	domain, owner, repo, err := resolve.ParseRemoteURL(trimmed)
	if err != nil || domain == "" {
		return entry
	}
	entry.Host = domain
	entry.Repository = repoDisplayName(owner, repo)
	entry.ForgeType = forgeTypeForDomain(domain, cfg)
	entry.Credentials = hasCredentialsForDomain(domain, cfg)
	return entry
}

func forgeTypeForDomain(domain string, cfg *config.Config) string {
	if flagForgeType != "" {
		return flagForgeType
	}
	if cfg != nil {
		if t := cfg.Domains[strings.ToLower(domain)].Type; t != "" {
			return t
		}
	}
	switch strings.ToLower(domain) {
	case "github.com":
		return string(forges.GitHub)
	case "gitlab.com":
		return string(forges.GitLab)
	case "codeberg.org":
		return string(forges.Gitea)
	case "codefloe.com":
		return string(forges.Arbinel)
	case "bitbucket.org":
		return string(forges.Bitbucket)
	case "tangled.org":
		return string(forges.Tangled)
	case "upstream.codes":
		return string(forges.GitHub)
	}
	return string(forges.Unknown)
}

func hasCredentialsForDomain(domain string, cfg *config.Config) bool {
	if domain == "" {
		return false
	}
	if resolve.TokenForDomainEnv(domain) != "" {
		return true
	}
	if cfg == nil {
		return false
	}
	ds := cfg.Domains[strings.ToLower(domain)]
	return ds.Token != "" || ds.TokenExec != ""
}

func printRemoteList(entries []remoteListEntry) error {
	p := printer()
	if p.Format == output.JSON {
		return p.PrintJSON(entries)
	}

	rows := make([][]string, len(entries))
	for i, e := range entries {
		rows[i] = e.row()
	}
	if p.Format == output.Plain {
		lines := make([]string, len(rows))
		for i, r := range rows {
			lines[i] = strings.Join(r, "\t")
		}
		p.PrintPlain(lines)
		return nil
	}

	p.PrintTable([]string{"REMOTE", "TYPE", "HOST", "REPOSITORY", "DEFAULT", "CREDENTIALS"}, rows)
	return nil
}

func (e remoteListEntry) row() []string {
	return []string{
		output.Sanitize(e.Remote),
		output.Sanitize(e.ForgeType),
		output.Sanitize(dashIfEmpty(e.Host)),
		output.Sanitize(dashIfEmpty(e.Repository)),
		yesNoWord(e.Default),
		yesNoWord(e.Credentials),
	}
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func yesNoWord(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
