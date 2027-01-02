package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

type releaseRepo struct {
	forge               forges.Forge
	owner, repo, domain string
}

func (r releaseRepo) String() string {
	return r.domain + "/" + repoDisplayName(r.owner, r.repo)
}

type assetCopy struct {
	Name   string `json:"name"`
	Status string `json:"status"` // copied, present, missing or failed
	Error  string `json:"error,omitempty"`
}

type releaseCopy struct {
	Release *forges.Release `json:"release"`
	Created bool            `json:"created"`
	Assets  []assetCopy     `json:"assets"`
}

func releaseCopyCmd() *cobra.Command {
	var flagFrom, flagTo string
	cmd := &cobra.Command{
		Use:   "copy <tag> --from <remote> --to <remote>",
		Short: "Copy a release and its assets to another remote",
		Long: "Copy a published release and its assets between two Git remotes. The tag must already exist on the destination. " +
			"Every asset is downloaded before the release is created.\n\n" +
			"A release that already exists on the destination is left untouched, and each asset is reported as present or missing. " +
			"Use forge release upload to add a missing one.\n\n" +
			"A release with assets can only be copied from GitHub, and its assets only to GitHub, Gitea, Forgejo and Arbinel. GitLab has no prereleases, so a prerelease becomes a normal release there.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagRepo != "" || flagHost != "" || flagRemote != "" || flagForgeType != "" {
				return fmt.Errorf("release copy takes --from and --to, not --repo (-R), --host, --remote or --forge-type")
			}
			if flagFrom == "" || flagTo == "" {
				return fmt.Errorf("--from and --to are required")
			}
			from, fromErr := resolveRelease(flagFrom)
			to, toErr := resolveRelease(flagTo)
			if err := errors.Join(fromErr, toErr); err != nil {
				return err
			}
			if from.domain == to.domain && strings.EqualFold(from.owner+"/"+from.repo, to.owner+"/"+to.repo) {
				return fmt.Errorf("remotes %q and %q point to the same repository", flagFrom, flagTo)
			}
			result, err := copyRelease(cmd.Context(), from, to, args[0])
			if err != nil {
				return err
			}
			return printReleaseCopy(result)
		},
	}
	cmd.Flags().StringVar(&flagFrom, "from", "", "Git remote to copy the release from")
	cmd.Flags().StringVar(&flagTo, "to", "", "Git remote to copy the release to")
	_ = cmd.RegisterFlagCompletionFunc("from", completeRemoteNames)
	_ = cmd.RegisterFlagCompletionFunc("to", completeRemoteNames)
	return cmd
}

func resolveRelease(remote string) (r releaseRepo, err error) {
	resolve.SetRemote(remote)
	r.forge, r.owner, r.repo, r.domain, err = resolve.Repo("", "")
	return r, err
}

func copyRelease(ctx context.Context, from, to releaseRepo, tag string) (*releaseCopy, error) {
	src, err := from.forge.Releases().Get(ctx, from.owner, from.repo, tag)
	if err == nil && src.Draft {
		err = fmt.Errorf("release %s is a draft, publish it before copying it", tag)
	} else if err == nil && src.TagName != tag {
		// Get falls back to the release ID, so a numeric tag can return an unrelated release.
		err = fmt.Errorf("release %s not found, pass its tag name", tag)
	}
	if err != nil {
		return nil, fmt.Errorf("source: %w", notSupported(err, "releases"))
	}
	result := &releaseCopy{Assets: []assetCopy{}}
	result.Release, err = to.forge.Releases().Get(ctx, to.owner, to.repo, src.TagName)
	var files []string
	// The same ID fallback applies on the destination.
	if errors.Is(err, forges.ErrNotFound) || (err == nil && result.Release.TagName != src.TagName) {
		dir, mkErr := os.MkdirTemp("", "forge-release-")
		if mkErr != nil {
			return nil, mkErr
		}
		defer func() { _ = os.RemoveAll(dir) }()
		// Download everything before creating the release, so a failed download leaves the destination as it was.
		for _, asset := range src.Assets {
			file, err := downloadAsset(ctx, from, dir, asset)
			if err != nil {
				return nil, fmt.Errorf("source: download %s: %w", asset.Name, notSupported(err, "downloading release assets"))
			}
			files = append(files, file)
		}
		var tags []forges.Tag
		tags, err = to.forge.Repos().ListTags(ctx, to.owner, to.repo)
		// Forges create a missing tag on the default branch, which may not be the released commit.
		if err == nil && !slices.ContainsFunc(tags, func(t forges.Tag) bool { return t.Name == src.TagName }) {
			err = fmt.Errorf("tag %s does not exist, push it first", src.TagName)
		}
		if err == nil {
			opts := forges.CreateReleaseOpts{TagName: src.TagName, Title: cmp.Or(strings.TrimSpace(src.Title), src.TagName), Body: src.Body, Prerelease: src.Prerelease}
			result.Release, err = to.forge.Releases().Create(ctx, to.owner, to.repo, opts)
			result.Created = true
		}
	}
	if err != nil {
		return nil, fmt.Errorf("destination: %w", notSupported(err, "releases"))
	}
	for n, asset := range src.Assets {
		c := assetCopy{Name: asset.Name, Status: "copied"}
		i := slices.IndexFunc(result.Release.Assets, func(a forges.ReleaseAsset) bool { return a.Name == asset.Name })
		switch {
		// GitLab reports no size for its assets.
		case i >= 0 && asset.Size != 0 && result.Release.Assets[i].Size != asset.Size:
			c.Status, c.Error = "failed", "already present with a different size"
		case i >= 0:
			c.Status = "present"
		case !result.Created:
			c.Status = "missing"
		default:
			if err := uploadAsset(ctx, to, src.TagName, files[n]); err != nil {
				c.Status, c.Error = "failed", err.Error()
			}
		}
		result.Assets = append(result.Assets, c)
	}
	return result, nil
}

// downloadAsset saves an asset in its own directory under dir and returns its path.
// The file keeps the asset's name because UploadAsset names the asset after the file it is given.
func downloadAsset(ctx context.Context, from releaseRepo, dir string, asset forges.ReleaseAsset) (string, error) {
	rc, err := from.forge.Releases().DownloadAsset(ctx, from.owner, from.repo, asset.ID)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	dir, err = os.MkdirTemp(dir, "")
	if err != nil {
		return "", err
	}
	f, err := os.Create(filepath.Join(dir, filepath.Base(asset.Name)))
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, rc)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if asset.Size != 0 && n != int64(asset.Size) {
		return "", fmt.Errorf("got %d of %d bytes", n, asset.Size)
	}
	return f.Name(), nil
}

func uploadAsset(ctx context.Context, to releaseRepo, tag, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := to.forge.Releases().UploadAsset(ctx, to.owner, to.repo, tag, f); err != nil {
		return fmt.Errorf("upload: %w", notSupported(err, "uploading release assets"))
	}
	return nil
}

// printReleaseCopy returns an error when the destination does not have every asset.
func printReleaseCopy(result *releaseCopy) error {
	status := map[bool]string{true: "created", false: "already exists"}[result.Created]
	lines := []string{result.Release.TagName + " " + status, result.Release.HTMLURL}
	absent := 0
	for _, a := range result.Assets {
		if a.Status == "missing" || a.Status == "failed" {
			absent++
		}
		lines = append(lines, strings.TrimSuffix(a.Status+"  "+a.Name+": "+a.Error, ": "))
	}
	if p := printer(); p.Format != output.JSON {
		for _, line := range lines {
			_, _ = fmt.Fprintln(os.Stdout, output.Sanitize(line))
		}
	} else if err := p.PrintJSON(result); err != nil {
		return err
	}
	if absent > 0 {
		return fmt.Errorf("%d of %d assets were not copied", absent, len(result.Assets))
	}
	return nil
}
