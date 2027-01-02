package gitea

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

func TestGiteaCreateMirror(t *testing.T) {
	var got map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/repos/octocat/hello-world/push_mirrors", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"remote_name":"remote_mirror_x","interval":"8h0m0s"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	err := New(srv.URL, "test-token", nil).(forge.RepoMirrorer).CreateMirror(context.Background(), "octocat", "hello-world", forge.CreateMirrorOpts{
		Direction: forge.MirrorPush, URL: "https://example.com/o/r.git", Username: "bot", Password: "fake-pass",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]any{
		"remote_address": "https://example.com/o/r.git", "remote_username": "bot", "remote_password": "fake-pass",
		"interval": "8h0m0s", "sync_on_commit": true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("request = %v, want %v", got, want)
	}
}

func TestGiteaCreateMirrorErrors(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"push mirrors are disabled"}`))
	}))
	defer srv.Close()
	m := New(srv.URL, "test-token", nil).(forge.RepoMirrorer)

	err := m.CreateMirror(context.Background(), "octocat", "hello-world", forge.CreateMirrorOpts{Direction: forge.MirrorPull})
	if !errors.Is(err, forge.ErrNotSupported) || requests != 0 {
		t.Errorf("pull: err = %v after %d requests, want ErrNotSupported after none", err, requests)
	}
	err = m.CreateMirror(context.Background(), "octocat", "hello-world", forge.CreateMirrorOpts{Direction: forge.MirrorPush})
	if !errors.Is(err, forge.ErrUnauthorized) || !strings.Contains(err.Error(), "push mirrors are disabled") {
		t.Errorf("push: err = %v, want ErrUnauthorized with the server's message", err)
	}

	requests = 0
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = m.CreateMirror(ctx, "octocat", "hello-world", forge.CreateMirrorOpts{Direction: forge.MirrorPush})
	if !errors.Is(err, context.Canceled) || requests != 0 {
		t.Errorf("canceled: err = %v after %d requests, want context.Canceled after none", err, requests)
	}
}
