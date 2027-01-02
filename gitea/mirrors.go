package gitea

import (
	"context"

	forge "github.com/git-pkgs/forge"

	"code.gitea.io/sdk/gitea"
)

// mirrorInterval is the default of Gitea's and Forgejo's web interface. Their
// API has no default and rejects a request without an interval.
const mirrorInterval = "8h0m0s"

// MirrorDirections leaves out pull mirrors because Gitea and Forgejo only
// create those together with a new repository.
func (f *giteaForge) MirrorDirections() []forge.MirrorDirection {
	return []forge.MirrorDirection{forge.MirrorPush}
}

func (f *giteaForge) CreateMirror(ctx context.Context, owner, repo string, opts forge.CreateMirrorOpts) error {
	if opts.Direction != forge.MirrorPush {
		return forge.ErrNotSupported
	}
	_, resp, err := f.client.PushMirrors(owner, repo, gitea.CreatePushMirrorOption{
		RemoteAddress:  opts.URL,
		RemoteUsername: opts.Username,
		RemotePassword: opts.Password,
		Interval:       mirrorInterval,
		SyncONCommit:   true,
	})
	if err != nil {
		return wrapErr("create push mirror", resp, err)
	}
	return nil
}
