package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/resolve"
)

// copyReleaseService holds one release and logs what is written to it.
type copyReleaseService struct {
	mockReleaseService
	release *forges.Release
	log     []string
}

func (s *copyReleaseService) Get(context.Context, string, string, string) (*forges.Release, error) {
	if s.release == nil {
		return nil, forges.ErrNotFound
	}
	return s.release, nil
}

func (s *copyReleaseService) Create(_ context.Context, _, _ string, o forges.CreateReleaseOpts) (*forges.Release, error) {
	s.log = append(s.log, fmt.Sprintf("create %s %s %s %v", o.TagName, o.Title, o.Body, o.Prerelease))
	return &forges.Release{TagName: o.TagName}, nil
}

func (s *copyReleaseService) DownloadAsset(_ context.Context, _, _ string, id int64) (io.ReadCloser, error) {
	if id == 0 {
		return nil, forges.ErrNotSupported
	}
	return io.NopCloser(strings.NewReader(fmt.Sprintf("body%d", id))), nil
}

func (s *copyReleaseService) UploadAsset(_ context.Context, _, _, tag string, file *os.File) (*forges.ReleaseAsset, error) {
	if filepath.Base(file.Name()) == "full" {
		return nil, errors.New("no space")
	}
	body, err := io.ReadAll(file)
	s.log = append(s.log, fmt.Sprintf("upload %s %s %s", tag, filepath.Base(file.Name()), body))
	return &forges.ReleaseAsset{}, err
}

type tagRepoService struct{ forges.RepoService }

func (tagRepoService) ListTags(context.Context, string, string) ([]forges.Tag, error) {
	return []forges.Tag{{Name: "v1"}}, nil
}

func TestCopyRelease(t *testing.T) {
	a, b := forges.ReleaseAsset{ID: 1, Name: "a", Size: 5}, forges.ReleaseAsset{ID: 2, Name: "b", Size: 5}
	source := forges.Release{TagName: "v1", Title: "One", Body: "Notes", Prerelease: true, Assets: []forges.ReleaseAsset{a, b}}
	const created = "create v1 One Notes true"

	tests := []struct {
		name, tag                    string
		edit                         func(src *forges.Release)
		dst                          *forges.Release
		wantAssets, wantLog, wantErr string
	}{
		{name: "new", wantAssets: "[{a copied } {b copied }]", wantLog: created + ",upload v1 a body1,upload v1 b body2"},
		{name: "ID fallback found another release", dst: &forges.Release{TagName: "v0"}, wantAssets: "[{a copied } {b copied }]", wantLog: created + ",upload v1 a body1,upload v1 b body2"},
		{name: "existing is untouched", dst: &forges.Release{TagName: "v1", Assets: []forges.ReleaseAsset{a}}, wantAssets: "[{a present } {b missing }]", wantErr: "1 of 2"},
		{name: "partial upload", dst: &forges.Release{TagName: "v1", Assets: []forges.ReleaseAsset{{Name: "a"}, b}}, wantAssets: "[{a failed already present with a different size} {b present }]", wantErr: "1 of 2"},
		{name: "failed upload and no title", edit: func(r *forges.Release) { r.Title, r.Assets = "", []forges.ReleaseAsset{{ID: 1, Name: "full"}, b} },
			wantAssets: "[{full failed upload: no space} {b copied }]",
			wantLog:    "create v1 v1 Notes true,upload v1 b body2", wantErr: "1 of 2"},
		{name: "failed download creates nothing", edit: func(r *forges.Release) { r.Assets = []forges.ReleaseAsset{a, {Name: "x"}} },
			wantErr: "download x: downloading release assets is not supported by this forge"},
		{name: "short download", edit: func(r *forges.Release) { r.Assets = []forges.ReleaseAsset{{ID: 1, Name: "a", Size: 9}} },
			wantErr: "download a: got 5 of 9 bytes"},
		{name: "source ID fallback found another release", edit: func(r *forges.Release) { r.TagName = "v0" }, wantErr: "pass its tag name"},
		{name: "tag not pushed", tag: "v2", edit: func(r *forges.Release) { r.TagName = "v2" }, wantErr: "push it first"},
		{name: "draft", edit: func(r *forges.Release) { r.Draft = true }, wantErr: "draft"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := source
			if tt.edit != nil {
				tt.edit(&src)
			}
			dst := &copyReleaseService{release: tt.dst}
			result, err := copyRelease(context.Background(),
				releaseRepo{forge: &mockForge{releaseService: &copyReleaseService{release: &src}}},
				releaseRepo{forge: &mockForge{releaseService: dst, repoService: tagRepoService{}}}, cmp.Or(tt.tag, "v1"))
			if err == nil {
				if got := fmt.Sprint(result.Assets); got != tt.wantAssets {
					t.Errorf("assets = %s, want %s", got, tt.wantAssets)
				}
				err = printReleaseCopy(result)
			}
			if got := strings.Join(dst.log, ","); got != tt.wantLog {
				t.Errorf("writes = %s, want %s", got, tt.wantLog)
			}
			if (err == nil) != (tt.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestReleaseCopyRemotes(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init")
	mustGit(t, dir, "remote", "add", "github", "https://github.com/acme/tool.git")
	mustGit(t, dir, "remote", "add", "again", "git@github.com:Acme/tool.git")
	t.Chdir(dir)
	t.Cleanup(func() { flagForgeType = "" })
	t.Cleanup(resolve.UseDefaultRemote)
	for remote, want := range map[string]string{"again": "same repository", "nope": "nope", "": "required", "gitea": "--forge-type"} {
		flagForgeType = map[string]string{"gitea": "gitea"}[remote]
		cmd := releaseCopyCmd()
		cmd.SetArgs([]string{"v1", "--from", "github", "--to", remote})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--to %q: err = %v, want %q", remote, err, want)
		}
	}
}
