//go:build !tinygo

package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	forge "github.com/git-pkgs/forge"
)

func TestGitLabCreateMirror(t *testing.T) {
	tests := []struct {
		name, request string
		opts          forge.CreateMirrorOpts
		want          map[string]any
	}{
		{
			name:    "push",
			request: "POST /api/v4/projects/group%2Fsub%2Frepo/remote_mirrors",
			opts:    forge.CreateMirrorOpts{Direction: forge.MirrorPush, URL: "https://example.com/o/r.git", Username: "bot", Password: "p@ss/word"},
			want:    map[string]any{"enabled": true, "url": "https://bot:p%40ss%2Fword@example.com/o/r.git"},
		},
		{
			name:    "pull",
			request: "PUT /api/v4/projects/group%2Fsub%2Frepo/mirror/pull",
			opts:    forge.CreateMirrorOpts{Direction: forge.MirrorPull, URL: "https://example.com/o/r.git", Username: "bot", Password: "p@ss/word"},
			want:    map[string]any{"enabled": true, "url": "https://example.com/o/r.git", "auth_user": "bot", "auth_password": "p@ss/word"},
		},
		{
			name:    "public pull",
			request: "PUT /api/v4/projects/group%2Fsub%2Frepo/mirror/pull",
			opts:    forge.CreateMirrorOpts{Direction: forge.MirrorPull, URL: "https://example.com/o/r.git"},
			want:    map[string]any{"enabled": true, "url": "https://example.com/o/r.git"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var request string
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request = r.Method + " " + r.URL.EscapedPath()
				_ = json.NewDecoder(r.Body).Decode(&got)
				_, _ = w.Write([]byte(`{"id":1,"enabled":true}`))
			}))
			defer srv.Close()

			if err := New(srv.URL, "test-token", nil).(forge.RepoMirrorer).CreateMirror(context.Background(), "group/sub", "repo", tt.opts); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertEqual(t, "request", tt.request, request)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("body = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGitLabCreateMirrorErrors(t *testing.T) {
	requests, status := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	m := New(srv.URL, "test-token", nil).(forge.RepoMirrorer)

	err := m.CreateMirror(context.Background(), "o", "r", forge.CreateMirrorOpts{Direction: "both"})
	if !errors.Is(err, forge.ErrNotSupported) || requests != 0 {
		t.Errorf("both: err = %v after %d requests, want ErrNotSupported after none", err, requests)
	}
	for _, tt := range []struct {
		direction forge.MirrorDirection
		status    int
		want      error
		hint      bool
	}{
		{forge.MirrorPull, http.StatusNotFound, forge.ErrNotFound, true},
		{forge.MirrorPull, http.StatusForbidden, forge.ErrUnauthorized, true},
		{forge.MirrorPush, http.StatusNotFound, forge.ErrNotFound, false},
		{forge.MirrorPush, http.StatusForbidden, forge.ErrUnauthorized, false},
	} {
		status = tt.status
		err = m.CreateMirror(context.Background(), "o", "r", forge.CreateMirrorOpts{Direction: tt.direction})
		if !errors.Is(err, tt.want) || strings.Contains(err.Error(), "may need GitLab Premium or Ultimate") != tt.hint {
			t.Errorf("%s with %d: err = %v, want %v, tier hint %v", tt.direction, tt.status, err, tt.want, tt.hint)
		}
	}
}
