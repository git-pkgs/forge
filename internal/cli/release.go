package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

const (
	defaultReleaseLimit = 30
	releaseAssetArgs    = 2
)

var releaseCmd = &cobra.Command{
	Use:   "release",
	Short: "Manage releases",
}

func init() {
	rootCmd.AddCommand(releaseCmd)
	releaseCmd.AddCommand(releaseListCmd())
	releaseCmd.AddCommand(releaseViewCmd())
	releaseCmd.AddCommand(releaseCreateCmd())
	releaseCmd.AddCommand(releaseEditCmd())
	releaseCmd.AddCommand(releaseDeleteCmd())
	releaseCmd.AddCommand(releaseUploadCmd())
	releaseCmd.AddCommand(releaseDownloadCmd())
}

func releaseListCmd() *cobra.Command {
	var flagLimit int

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List releases",
		RunE: func(cmd *cobra.Command, args []string) error {
			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.ListReleaseOpts{
				Limit: flagLimit,
			}

			releases, err := forge.Releases().List(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return notSupported(err, "releases")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(releases)
			}

			if p.Format == output.Plain {
				lines := make([]string, len(releases))
				for i, r := range releases {
					lines[i] = r.TagName
				}
				p.PrintPlain(lines)
				return nil
			}

			headers := []string{"TAG", "TITLE", "DRAFT", "PRERELEASE", "PUBLISHED"}
			rows := make([][]string, len(releases))
			for i, r := range releases {
				published := ""
				if !r.PublishedAt.IsZero() {
					published = r.PublishedAt.Format("2006-01-02")
				}
				rows[i] = []string{
					output.Sanitize(r.TagName),
					output.Sanitize(r.Title),
					fmt.Sprintf("%v", r.Draft),
					fmt.Sprintf("%v", r.Prerelease),
					published,
				}
			}
			p.PrintTable(headers, rows)
			return nil
		},
	}

	cmd.Flags().IntVarP(&flagLimit, "limit", "L", defaultReleaseLimit, "Maximum number of releases")
	return cmd
}

func releaseViewCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "view <tag>",
		Short: "View a release",
		Long:  "View a release. Pass the release ID instead of the tag to target a draft release, since drafts cannot be looked up by tag.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tag := args[0]

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			release, err := forge.Releases().Get(cmd.Context(), owner, repoName, tag)
			if err != nil {
				return notSupported(err, "releases")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(release)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", output.Sanitize(release.TagName), output.Sanitize(release.Title))
			if release.Draft {
				_, _ = fmt.Fprintln(os.Stdout, "Draft: true")
			}
			if release.Prerelease {
				_, _ = fmt.Fprintln(os.Stdout, "Prerelease: true")
			}
			if !release.PublishedAt.IsZero() {
				_, _ = fmt.Fprintf(os.Stdout, "Published: %s\n", release.PublishedAt.Format("2006-01-02"))
			}
			if release.HTMLURL != "" {
				_, _ = fmt.Fprintf(os.Stdout, "URL: %s\n", release.HTMLURL)
			}

			if len(release.Assets) > 0 {
				_, _ = fmt.Fprintln(os.Stdout)
				_, _ = fmt.Fprintln(os.Stdout, "Assets:")
				for _, a := range release.Assets {
					_, _ = fmt.Fprintf(os.Stdout, "  %s (%d bytes)\n", output.Sanitize(a.Name), a.Size)
				}
			}

			if release.Body != "" {
				_, _ = fmt.Fprintln(os.Stdout)
				_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(release.Body))
			}

			return nil
		},
	}
}

func releaseCreateCmd() *cobra.Command {
	var (
		flagTag        string
		flagTitle      string
		flagBody       string
		flagTarget     string
		flagDraft      bool
		flagPrerelease bool
		flagNotes      bool
		flagRemotes    []string
	)

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a release",
		Long: "Create a release. Repeat --remote to publish the same release to several named remotes; " +
			"each remote is reported on its own and a failure on one does not stop the others.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagTag == "" {
				return fmt.Errorf("--tag is required")
			}

			title := flagTitle
			if title == "" {
				title = flagTag
			}

			opts := forges.CreateReleaseOpts{
				TagName:       flagTag,
				Title:         title,
				Body:          flagBody,
				Target:        flagTarget,
				Draft:         flagDraft,
				Prerelease:    flagPrerelease,
				GenerateNotes: flagNotes,
			}

			switch len(flagRemotes) {
			case 0:
			case 1:
				// A single remote behaves exactly like the global --remote did.
				resolve.SetRemote(flagRemotes[0])
			default:
				return createReleaseOnRemotes(cmd, flagRemotes, opts)
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			release, err := forge.Releases().Create(cmd.Context(), owner, repoName, opts)
			if err != nil {
				return notSupported(err, "releases")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(release)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", output.Sanitize(release.TagName), output.Sanitize(release.Title))
			if release.HTMLURL != "" {
				_, _ = fmt.Fprintln(os.Stdout, release.HTMLURL)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&flagTag, "tag", "", "Tag name for the release")
	cmd.Flags().StringVarP(&flagTitle, "title", "t", "", "Release title (defaults to tag)")
	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "Release description")
	cmd.Flags().StringVar(&flagTarget, "target", "", "Target branch or commit")
	cmd.Flags().BoolVar(&flagDraft, "draft", false, "Create as draft")
	cmd.Flags().BoolVar(&flagPrerelease, "prerelease", false, "Mark as prerelease")
	cmd.Flags().BoolVar(&flagNotes, "generate-notes", false, "Auto-generate release notes")
	cmd.Flags().StringArrayVar(&flagRemotes, "remote", nil, "Git remote to publish to; repeat to publish to several (default: the usual remote)")
	_ = cmd.RegisterFlagCompletionFunc("remote", completeRemoteNames)
	return cmd
}

type releaseTarget struct {
	Remote string
	Forge  forges.Forge
	Owner  string
	Repo   string
	Domain string
}

type releaseOutcome struct {
	Remote     string          `json:"remote"`
	Repository string          `json:"repository"`
	Release    *forges.Release `json:"release,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// resolveReleaseTargets resolves every remote before the first publish, so a typo in a later --remote cannot leave earlier ones half done.
func resolveReleaseTargets(remotes []string, flagForgeType string) ([]releaseTarget, []string, error) {
	var (
		targets []releaseTarget
		skipped []string
		seen    = map[string]string{}
	)
	for _, name := range remotes {
		if name == "" {
			return nil, nil, fmt.Errorf("--remote needs a remote name")
		}
	}
	for _, name := range remotes {
		resolve.SetRemote(name)
		forge, owner, repoName, domain, err := resolve.Repo("", flagForgeType)
		if err != nil {
			return nil, nil, fmt.Errorf("remote %q: %w", name, err)
		}
		key := strings.ToLower(domain + "/" + owner + "/" + repoName)
		if first, dup := seen[key]; dup {
			skipped = append(skipped, fmt.Sprintf("skipping remote %q: same repository as %q", name, first))
			continue
		}
		seen[key] = name
		targets = append(targets, releaseTarget{Remote: name, Forge: forge, Owner: owner, Repo: repoName, Domain: domain})
	}
	return targets, skipped, nil
}

func createReleases(ctx context.Context, targets []releaseTarget, opts forges.CreateReleaseOpts) []releaseOutcome {
	outcomes := make([]releaseOutcome, 0, len(targets))
	for _, t := range targets {
		out := releaseOutcome{Remote: t.Remote, Repository: t.Domain + "/" + repoDisplayName(t.Owner, t.Repo)}
		release, err := t.Forge.Releases().Create(ctx, t.Owner, t.Repo, opts)
		if err != nil {
			out.Error = notSupported(err, "releases").Error()
		} else {
			out.Release = release
		}
		outcomes = append(outcomes, out)
	}
	return outcomes
}

func releaseOutcomesError(outcomes []releaseOutcome) error {
	failed := 0
	for _, o := range outcomes {
		if o.Error != "" {
			failed++
		}
	}
	if failed == 0 {
		return nil
	}
	return fmt.Errorf("release failed on %d of %d remotes", failed, len(outcomes))
}

func createReleaseOnRemotes(cmd *cobra.Command, remotes []string, opts forges.CreateReleaseOpts) error {
	if flagRepo != "" {
		return fmt.Errorf("--remote cannot be combined with --repo (-R)")
	}
	if flagHost != "" {
		return fmt.Errorf("--host cannot be combined with several --remote flags: it would send every remote to the same host")
	}
	targets, skipped, err := resolveReleaseTargets(remotes, flagForgeType)
	if err != nil {
		return err
	}
	outcomes := createReleases(cmd.Context(), targets, opts)
	return printReleaseOutcomes(printer(), os.Stderr, skipped, outcomes)
}

// printReleaseOutcomes writes the notes to notes, then the outcomes to p.Out, and returns the error for any failed remote.
func printReleaseOutcomes(p *output.Printer, notes io.Writer, skipped []string, outcomes []releaseOutcome) error {
	for _, note := range skipped {
		_, _ = fmt.Fprintln(notes, note)
	}
	if p.Format == output.JSON {
		if err := p.PrintJSON(outcomes); err != nil {
			return err
		}
		return releaseOutcomesError(outcomes)
	}
	for _, o := range outcomes {
		if o.Error != "" {
			_, _ = fmt.Fprintf(p.Out, "%s (%s): failed: %s\n", output.Sanitize(o.Remote), output.Sanitize(o.Repository), output.Sanitize(o.Error))
			continue
		}
		_, _ = fmt.Fprintf(p.Out, "%s (%s): %s %s\n", output.Sanitize(o.Remote), output.Sanitize(o.Repository), output.Sanitize(o.Release.TagName), output.Sanitize(o.Release.Title))
		if o.Release.HTMLURL != "" {
			_, _ = fmt.Fprintln(p.Out, o.Release.HTMLURL)
		}
	}
	return releaseOutcomesError(outcomes)
}

func releaseEditCmd() *cobra.Command {
	var (
		flagTitle      string
		flagBody       string
		flagTarget     string
		flagTagName    string
		flagDraft      bool
		flagPrerelease bool
	)

	cmd := &cobra.Command{
		Use:   "edit <tag>",
		Short: "Edit a release",
		Long:  "Edit a release. Pass the release ID instead of the tag to target a draft release, since drafts cannot be looked up by tag.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tag := args[0]

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			opts := forges.UpdateReleaseOpts{}
			if cmd.Flags().Changed("title") {
				opts.Title = &flagTitle
			}
			if cmd.Flags().Changed("body") {
				opts.Body = &flagBody
			}
			if cmd.Flags().Changed("target") {
				opts.Target = &flagTarget
			}
			if cmd.Flags().Changed("tag") {
				opts.TagName = &flagTagName
			}
			if cmd.Flags().Changed("draft") {
				opts.Draft = &flagDraft
			}
			if cmd.Flags().Changed("prerelease") {
				opts.Prerelease = &flagPrerelease
			}

			release, err := forge.Releases().Update(cmd.Context(), owner, repoName, tag, opts)
			if err != nil {
				return notSupported(err, "releases")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(release)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", output.Sanitize(release.TagName), output.Sanitize(release.Title))
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagTitle, "title", "t", "", "Set the title")
	cmd.Flags().StringVarP(&flagBody, "body", "b", "", "Set the description")
	cmd.Flags().StringVar(&flagTarget, "target", "", "Set the target branch or commit")
	cmd.Flags().StringVar(&flagTagName, "tag", "", "Set the tag name")
	cmd.Flags().BoolVar(&flagDraft, "draft", false, "Set draft status")
	cmd.Flags().BoolVar(&flagPrerelease, "prerelease", false, "Set prerelease status")
	return cmd
}

func releaseDeleteCmd() *cobra.Command {
	var flagYes bool

	cmd := &cobra.Command{
		Use:   "delete <tag>",
		Short: "Delete a release",
		Long:  "Delete a release. Pass the release ID instead of the tag to target a draft release, since drafts cannot be looked up by tag.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tag := args[0]

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			if !flagYes {
				if err := confirm(fmt.Sprintf("Delete release %q in %s? [y/N] ", tag, repoDisplayName(owner, repoName))); err != nil {
					return err
				}
			}

			if err := forge.Releases().Delete(cmd.Context(), owner, repoName, tag); err != nil {
				return notSupported(err, "releases")
			}

			_, _ = fmt.Fprintf(os.Stdout, "Deleted %s\n", tag)
			return nil
		},
	}

	cmd.Flags().BoolVarP(&flagYes, "yes", "y", false, "Skip confirmation")
	return cmd
}

// uploadTagAndFile resolves the release tag and file for "release upload". The tag comes from --tag with the file as
// the only argument, or from the first of two positional arguments. tagChanged must be
// cmd.Flags().Changed("tag"): an explicitly empty --tag is an error, not an unset flag, so an
// unset script variable cannot silently select positional mode.
func uploadTagAndFile(flagTag string, tagChanged bool, args []string) (tag, file string, err error) {
	if tagChanged {
		if flagTag == "" {
			return "", "", fmt.Errorf("--tag value must not be empty")
		}
		if len(args) != 1 {
			return "", "", fmt.Errorf("with --tag, expected one <file> argument, got %d", len(args))
		}
		return flagTag, args[0], nil
	}
	if len(args) != releaseAssetArgs {
		return "", "", fmt.Errorf("expected <tag> <file> (or --tag <tag> <file>), got %d argument(s)", len(args))
	}
	return args[0], args[1], nil
}

func releaseUploadCmd() *cobra.Command {
	var flagTag string

	cmd := &cobra.Command{
		Use:   "upload (<tag> <file> | --tag <tag> <file>)",
		Short: "Upload an asset to a release",
		Long:  "Upload an asset to a release. Pass the release ID instead of the tag to target a draft release, since drafts cannot be looked up by tag.",
		Args: func(cmd *cobra.Command, args []string) error {
			_, _, err := uploadTagAndFile(flagTag, cmd.Flags().Changed("tag"), args)
			return err
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			tag, filePath, err := uploadTagAndFile(flagTag, cmd.Flags().Changed("tag"), args)
			if err != nil {
				return err
			}

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			f, err := os.Open(filePath)
			if err != nil {
				return fmt.Errorf("opening file: %w", err)
			}
			defer func() { _ = f.Close() }()

			asset, err := forge.Releases().UploadAsset(cmd.Context(), owner, repoName, tag, f)
			if err != nil {
				return notSupported(err, "releases")
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(asset)
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s (%d bytes)\n", asset.Name, asset.Size)
			if asset.DownloadURL != "" {
				_, _ = fmt.Fprintln(os.Stdout, asset.DownloadURL)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&flagTag, "tag", "", "Tag name of the release (alternative to the positional <tag>)")
	return cmd
}

func releaseDownloadCmd() *cobra.Command {
	var flagOutput string

	cmd := &cobra.Command{
		Use:   "download <tag> <asset-name>",
		Short: "Download a release asset",
		Long:  "Downloads a release asset by first listing assets to find the matching name, then downloading by ID. Pass the release ID instead of the tag to target a draft release, since drafts cannot be looked up by tag.",
		Args:  cobra.ExactArgs(releaseAssetArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			tag := args[0]
			assetName := args[1]

			forge, owner, repoName, _, err := resolve.Repo(flagRepo, flagForgeType)
			if err != nil {
				return err
			}

			release, err := forge.Releases().Get(cmd.Context(), owner, repoName, tag)
			if err != nil {
				return notSupported(err, "releases")
			}

			var assetID int64
			for _, a := range release.Assets {
				if a.Name == assetName {
					assetID = a.ID
					break
				}
			}
			if assetID == 0 {
				return fmt.Errorf("asset %q not found in release %s", assetName, tag)
			}

			rc, err := forge.Releases().DownloadAsset(cmd.Context(), owner, repoName, assetID)
			if err != nil {
				return notSupported(err, "releases")
			}
			defer func() { _ = rc.Close() }()

			outPath := flagOutput
			if outPath == "" {
				outPath = assetName
			}

			out, err := os.Create(outPath)
			if err != nil {
				return fmt.Errorf("creating output file: %w", err)
			}
			defer func() { _ = out.Close() }()

			if _, err := out.ReadFrom(rc); err != nil {
				return fmt.Errorf("writing file: %w", err)
			}

			_, _ = fmt.Fprintf(os.Stdout, "Downloaded %s\n", outPath)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagOutput, "output-file", "O", "", "Output file path (defaults to asset name)")
	return cmd
}
