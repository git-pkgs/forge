//go:build !tinygo

package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	forge "github.com/git-pkgs/forge"

	gitlab "gitlab.com/gitlab-org/api/client-go"
)

func (f *gitLabForge) MirrorDirections() []forge.MirrorDirection {
	return []forge.MirrorDirection{forge.MirrorPush, forge.MirrorPull}
}

func (f *gitLabForge) CreateMirror(ctx context.Context, owner, repo string, opts forge.CreateMirrorOpts) error {
	pid := owner + "/" + repo
	var (
		resp *gitlab.Response
		err  error
	)
	switch opts.Direction {
	case forge.MirrorPush:
		// The push mirror API only takes credentials as part of the URL.
		u, parseErr := url.Parse(opts.URL)
		if parseErr != nil {
			return errors.New("gitlab: invalid mirror URL")
		}
		if opts.Username != "" || opts.Password != "" {
			u.User = url.UserPassword(opts.Username, opts.Password)
		}
		_, resp, err = f.client.ProjectMirrors.AddProjectMirror(pid, &gitlab.AddProjectMirrorOptions{
			URL:     gitlab.Ptr(u.String()),
			Enabled: gitlab.Ptr(true),
		}, gitlab.WithContext(ctx))
	case forge.MirrorPull:
		glOpts := &gitlab.ConfigureProjectPullMirrorOptions{
			URL:     gitlab.Ptr(opts.URL),
			Enabled: gitlab.Ptr(true),
		}
		if opts.Username != "" || opts.Password != "" {
			glOpts.AuthUser = gitlab.Ptr(opts.Username)
			glOpts.AuthPassword = gitlab.Ptr(opts.Password)
		}
		_, resp, err = f.client.Projects.ConfigureProjectPullMirror(pid, glOpts, gitlab.WithContext(ctx))
	default:
		return forge.ErrNotSupported
	}
	if err == nil {
		return nil
	}
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		if opts.Direction == forge.MirrorPull {
			return fmt.Errorf("%w (pull mirroring needs GitLab Premium or Ultimate)", forge.ErrNotFound)
		}
		return forge.ErrNotFound
	}
	return wrapErr(err)
}
