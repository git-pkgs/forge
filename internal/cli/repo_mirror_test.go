package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/git-pkgs/forge/internal/config"
	"github.com/git-pkgs/forge/internal/resolve"
)

// fakeMirrorForge answers repository lookups for every backend and records
// writes. A failing one repeats the request body in its error.
func fakeMirrorForge(t *testing.T, fail bool, writes *[]string) string {
	t.Helper()
	srv := httptest.NewServer(nil)
	t.Cleanup(srv.Close)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			clone := srv.URL + "/o/r.git"
			_, _ = fmt.Fprintf(w, `{"name":"r","owner":{"login":"o"},"clone_url":%q,"http_url_to_repo":%q}`, clone, clone)
			return
		}
		body, _ := io.ReadAll(r.Body)
		*writes = append(*writes, r.Method+" "+r.URL.EscapedPath()+" "+string(body))
		if fail {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"message":%q}`, "rejected "+string(body))
			return
		}
		_, _ = w.Write([]byte(`{"id":1}`))
	})
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestRepoMirror(t *testing.T) {
	const token = "fake@to&ken"
	creds := []string{"--username", "bot", "--token-cmd", "git config test.token"}
	tests := []struct {
		name, from, to, direction string
		args                      []string
		noYes, fail               bool
		wantWrite                 string // path of the one write expected
		wantErr                   string
	}{
		{name: "gitlab push", from: "gitlab", to: "github", direction: "push", args: creds, wantWrite: "POST /api/v4/projects/o%2Fr/remote_mirrors"},
		{name: "gitlab pull", from: "github", to: "gitlab", direction: "pull", args: creds, wantWrite: "PUT /api/v4/projects/o%2Fr/mirror/pull"},
		{name: "public pull", from: "github", to: "gitlab", direction: "pull", wantWrite: "PUT /api/v4/projects/o%2Fr/mirror/pull"},
		{name: "gitea push", from: "gitea", to: "github", direction: "push", args: creds, wantWrite: "POST /api/v1/repos/o/r/push_mirrors"},
		{name: "json", from: "gitea", to: "github", direction: "push", args: append([]string{"-o", "json"}, creds...), wantWrite: "POST /api/v1/repos/o/r/push_mirrors"},
		{name: "API error", from: "gitea", to: "github", direction: "push", args: creds, fail: true, wantWrite: "POST /api/v1/repos/o/r/push_mirrors", wantErr: "rejected"},
		{name: "API error with token in URL", from: "gitlab", to: "github", direction: "push", args: creds, fail: true, wantWrite: "POST /api/v4/projects/o%2Fr/remote_mirrors", wantErr: "rejected"},
		{name: "unsupported forge", from: "github", to: "gitlab", direction: "push", args: creds, wantErr: "setting up a push mirror is not supported"},
		{name: "unsupported direction", from: "github", to: "gitea", direction: "pull", args: creds, wantErr: "setting up a pull mirror is not supported"},
		{name: "unknown direction", from: "gitlab", to: "github", direction: "both", args: creds, wantErr: "must be push or pull"},
		{name: "no direction", from: "gitlab", to: "github", args: creds, wantErr: "--direction are required"},
		{name: "no source", to: "github", direction: "push", args: creds, wantErr: "--direction are required"},
		{name: "no destination", from: "gitlab", direction: "push", args: creds, wantErr: "--direction are required"},
		{name: "push without token", from: "gitlab", to: "github", direction: "push", wantErr: "are required to push"},
		{name: "username without token", from: "github", to: "gitlab", direction: "pull", args: creds[:2], wantErr: "must be used together"},
		{name: "empty token", from: "gitlab", to: "github", direction: "push", args: []string{"--username", "bot", "--token-cmd", "cd ."}, wantErr: "printed nothing"},
		{name: "same repository", from: "gitlab", to: "gitlab", direction: "push", args: creds, wantErr: "same repository"},
		{name: "repo flag", from: "gitlab", to: "github", direction: "push", args: append([]string{"-R", "x/y"}, creds...), wantErr: "not --repo"},
		{name: "not confirmed", from: "gitlab", to: "github", direction: "push", args: creds, noYes: true, wantErr: "--yes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetCmd(rootCmd)
			resolve.ResetTestForge()
			config.ResetCache()
			t.Cleanup(func() {
				resetCmd(rootCmd)
				rootCmd.SetArgs(nil)
				resolve.UseDefaultRemote()
				config.ResetCache()
			})
			configHome, dir := t.TempDir(), t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", configHome)
			t.Setenv("FORGE_HOST", "")
			t.Setenv("FORGE_TOKEN", "")
			t.Setenv("FORGE_READ_ONLY", "")
			t.Chdir(dir)
			mustGit(t, dir, "init")
			mustGit(t, dir, "config", "test.token", token)

			var writes []string
			hosts, section := map[string]string{}, ""
			for _, name := range []string{"github", "gitlab", "gitea"} {
				hosts[name] = fakeMirrorForge(t, tt.fail, &writes)
				mustGit(t, dir, "remote", "add", name, "http://"+hosts[name]+"/o/r.git")
				section += "[" + hosts[name] + "]\nscheme = http\ntype = " + name + "\n"
			}
			if err := os.MkdirAll(filepath.Join(configHome, "forge"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(configHome, "forge", "config"), []byte(section), 0o600); err != nil {
				t.Fatal(err)
			}

			args := append([]string{"repo", "mirror", "--from", tt.from, "--to", tt.to, "--direction", tt.direction}, tt.args...)
			if !tt.noYes {
				args = append(args, "--yes")
			}
			rootCmd.SetArgs(args)
			stdout, err := captureStdout(t, rootCmd.Execute)

			if (err == nil) != (tt.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
			for _, secret := range []string{token, "fake%40to", `fake@to\u0026ken`} {
				if strings.Contains(stdout+fmt.Sprint(err), secret) {
					t.Errorf("token in output: %s%v", stdout, err)
				}
			}
			if tt.wantErr == "" {
				for _, want := range []string{hosts[tt.from] + "/o/r", hosts[tt.to] + "/o/r", tt.direction} {
					if !strings.Contains(stdout, want) {
						t.Errorf("stdout = %q, want it to name %q", stdout, want)
					}
				}
			}
			if tt.wantWrite == "" {
				if len(writes) != 0 {
					t.Errorf("writes = %v, want none", writes)
				}
				return
			}
			if len(writes) != 1 || !strings.HasPrefix(writes[0], tt.wantWrite+" ") {
				t.Fatalf("writes = %v, want one %s", writes, tt.wantWrite)
			}
			other := hosts[tt.to]
			if tt.direction == "pull" {
				other = hosts[tt.from]
			}
			if !strings.Contains(writes[0], other+"/o/r.git") {
				t.Errorf("write %s does not name %s", writes[0], other)
			}
			if sent := strings.Contains(writes[0], `fake@to\u0026ken`) || strings.Contains(writes[0], `fake%40to\u0026ken`); sent != (len(tt.args) > 0) {
				t.Errorf("token sent = %v in %s", sent, writes[0])
			}
		})
	}
}

func TestMirrorURL(t *testing.T) {
	const api, httpAPI = "https://example.com/api/v1", "http://example.com/api/v1"
	tests := []struct {
		clone, api string
		withToken  bool
		want       string
	}{
		{"https://example.com/o/r.git", api, true, "https://example.com/o/r.git"},
		{"https://user:pass@example.com/o/r.git", api, true, "https://example.com/o/r.git"},
		{"http://example.com/o/r.git", api, true, ""},
		{"http://example.com/o/r.git", api, false, "http://example.com/o/r.git"},
		{"http://example.com/o/r.git", httpAPI, true, "http://example.com/o/r.git"},
		{"ssh://git@example.com/o/r.git", api, true, ""},
		{"", api, true, ""},
	}
	for _, tt := range tests {
		got, err := mirrorURL(tt.clone, tt.api, tt.withToken)
		if got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("mirrorURL(%q, %q, %v) = %q, %v, want %q", tt.clone, tt.api, tt.withToken, got, err, tt.want)
		}
	}
}
