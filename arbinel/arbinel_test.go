package arbinel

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

// serve answers the one request a test makes and checks its method, escaped
// path and token.
func serve(t *testing.T, method, path string, status int, response string, body any) *arbinelForge {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method || r.URL.EscapedPath() != path {
			t.Errorf("got %s %s, want %s %s", r.Method, r.URL.EscapedPath(), method, path)
		}
		if got := r.Header.Get("Authorization"); got != "token secret" {
			t.Errorf("Authorization = %q", got)
		}
		if body != nil {
			if err := json.NewDecoder(r.Body).Decode(body); err != nil {
				t.Errorf("decoding request: %v", err)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL+"/", "secret", nil).(*arbinelForge)
}

func TestMoveIssue(t *testing.T) {
	var body map[string]string
	f := serve(t, "POST", "/api/v1/repos/o/r/issues/4/move", http.StatusOK,
		`{"number":9,"html_url":"https://x.test/new/r2/issues/9","repository":{"owner":"new","name":"r2"}}`, &body)
	got, err := f.MoveIssue(context.Background(), "o", "r", 4, "old", "r2")
	if err != nil {
		t.Fatal(err)
	}
	want := &forge.MovedIssue{Owner: "new", Repo: "r2", Number: 9, HTMLURL: "https://x.test/new/r2/issues/9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if body["owner"] != "old" || body["repo"] != "r2" {
		t.Errorf("body = %v", body)
	}
}

func TestGetPRConflicts(t *testing.T) {
	f := serve(t, "GET", "/api/v1/repos/o/r/pulls/4/conflicts", http.StatusOK, `{
		"head_sha":"h","base_sha":"b","resolvable":true,"signing_unavailable":false,
		"files":[{"path":"a.txt","kind":"text","marker_size":7,"segments":[
			{"context":"one\n"},{"conflict":{"ours":"o\n","base":"","theirs":"t\n"}}]}]}`, nil)
	got, err := f.GetPRConflicts(context.Background(), "o", "r", 4)
	if err != nil {
		t.Fatal(err)
	}
	want := &forge.PRConflicts{HeadSHA: "h", BaseSHA: "b", Resolvable: true, Files: []forge.PRConflictFile{{
		Path: "a.txt", Kind: "text", MarkerSize: 7,
		Segments: []forge.PRConflictSegment{{Context: "one\n"}, {Conflict: &forge.PRConflictHunk{Ours: "o\n", Theirs: "t\n"}}},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestResolvePRConflicts(t *testing.T) {
	var body map[string]any
	f := serve(t, "POST", "/api/v1/repos/o/r/pulls/4/conflicts", http.StatusOK, `{"sha":"m"}`, &body)
	sha, err := f.ResolvePRConflicts(context.Background(), "o", "r", 4, forge.ResolvePRConflictsOpts{
		HeadSHA: "h", BaseSHA: "b", Files: map[string]string{"a.txt": "<x>\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "m" {
		t.Errorf("sha = %q", sha)
	}
	want := map[string]any{"head_sha": "h", "base_sha": "b", "files": map[string]any{"a.txt": "<x>\n"}}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body = %v, want %v", body, want)
	}
}

func TestResolvePRConflictsRejectsBinary(t *testing.T) {
	f := New("http://127.0.0.1:0", "", nil).(*arbinelForge)
	_, err := f.ResolvePRConflicts(context.Background(), "o", "r", 4, forge.ResolvePRConflictsOpts{
		Files: map[string]string{"a.bin": "\xff\xfe"},
	})
	if err == nil || err.Error() != "a.bin is not UTF-8 text" {
		t.Errorf("err = %v", err)
	}
}

func TestPages(t *testing.T) {
	f := serve(t, "GET", "/api/v1/repos/o/r/pages/status", http.StatusOK,
		`{"build":"failed","site_id":"s","deploy_key_required":true,"deploy_key_present":false}`, nil)
	status, err := f.GetPagesStatus(context.Background(), "o", "r")
	if err != nil {
		t.Fatal(err)
	}
	if want := (forge.PagesStatus{Build: "failed", SiteID: "s", DeployKeyRequired: true}); *status != want {
		t.Errorf("got %+v, want %+v", *status, want)
	}

	f = serve(t, "GET", "/api/v1/repos/o/r/pages/log", http.StatusOK,
		`{"segments":[{"text":"build\n","color":"#fff"},{"text":"done\n"}]}`, nil)
	log, err := f.GetPagesLog(context.Background(), "o", "r")
	if err != nil {
		t.Fatal(err)
	}
	if log != "build\ndone\n" {
		t.Errorf("log = %q", log)
	}
}

func TestListPackageScansEscapesName(t *testing.T) {
	f := serve(t, "GET", "/api/v1/packages/o/container/team%2Fapp/1.0/vulnerabilities", http.StatusOK,
		`[{"platform":"linux/amd64","digest":"sha256:1","status":"done","summary":{"high":1},"vulnerabilities":[{"id":"CVE-1","severity":"High"}]}]`, nil)
	scans, err := f.ListPackageScans(context.Background(), "o", "container", "team/app", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(scans) != 1 || len(scans[0].Vulnerabilities) != 1 || scans[0].Vulnerabilities[0].ID != "CVE-1" ||
		scans[0].Summary == nil || scans[0].Summary.High != 1 {
		t.Errorf("scans = %+v", scans)
	}
}

func TestGetChangeID(t *testing.T) {
	for response, want := range map[string]string{`{"sha":"a","change_id":"kxyz"}`: "kxyz", `{"sha":"a"}`: ""} {
		f := serve(t, "GET", "/api/v1/repos/o/r/git/commits/feat%2Fx", http.StatusOK, response, nil)
		got, err := f.GetChangeID(context.Background(), "o", "r", "feat/x")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("change ID = %q, want %q", got, want)
		}
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		status int
		body   string
		want   error
	}{
		{http.StatusNotFound, `{}`, forge.ErrNotFound},
		{http.StatusForbidden, `{"message":"no"}`, forge.ErrUnauthorized},
		{http.StatusBadGateway, `<html>`, forge.ErrServerError},
	}
	for _, tt := range tests {
		f := serve(t, "GET", "/api/v1/repos/o/r/pages/status", tt.status, tt.body, nil)
		if _, err := f.GetPagesStatus(context.Background(), "o", "r"); !errors.Is(err, tt.want) {
			t.Errorf("status %d: err = %v, want %v", tt.status, err, tt.want)
		}
	}

	f := serve(t, "GET", "/api/v1/repos/o/r/pulls/4/conflicts", http.StatusConflict, `{"message":"no conflicts"}`, nil)
	_, err := f.GetPRConflicts(context.Background(), "o", "r", 4)
	if err == nil || !strings.HasPrefix(err.Error(), "no conflicts: forge: HTTP 409") {
		t.Errorf("err = %v", err)
	}

	f = New("http://127.0.0.1:0", "", nil).(*arbinelForge)
	if _, err := f.GetPagesStatus(context.Background(), "..", "r"); err == nil || !strings.Contains(err.Error(), "invalid path segment") {
		t.Errorf("err = %v", err)
	}
}

// Both the embedded Gitea backend and Arbinel's own endpoints must use the
// given client, which is what enforces read-only mode.
func TestReadOnlyClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("%s request reached the server", r.Method)
	}))
	defer srv.Close()

	ctx := context.Background()
	f := New(srv.URL, "", forge.ReadOnlyHTTPClient(nil)).(*arbinelForge)
	_, moveErr := f.MoveIssue(ctx, "o", "r", 1, "o", "r2")
	_, resolveErr := f.ResolvePRConflicts(ctx, "o", "r", 1, forge.ResolvePRConflictsOpts{})
	_, createErr := f.Issues().Create(ctx, "o", "r", forge.CreateIssueOpts{Title: "x"})
	for name, err := range map[string]error{"move": moveErr, "resolve": resolveErr, "create": createErr} {
		if !errors.Is(err, forge.ErrReadOnly) {
			t.Errorf("%s: err = %v, want ErrReadOnly", name, err)
		}
	}
}

func TestRejectsRedirectWithoutLocation(t *testing.T) {
	f := serve(t, "GET", "/api/v1/repos/o/r/pages/status", http.StatusMultipleChoices, `{"build":"succeeded"}`, nil)
	if _, err := f.GetPagesStatus(context.Background(), "o", "r"); err == nil {
		t.Error("expected an error")
	}
}

func TestRejectsLargeResponse(t *testing.T) {
	old := maxResponseBody
	maxResponseBody = 16
	t.Cleanup(func() { maxResponseBody = old })
	f := serve(t, "GET", "/api/v1/repos/o/r/pages/status", http.StatusOK, `{"build":"succeeded","site_id":"x"}`, nil)
	if _, err := f.GetPagesStatus(context.Background(), "o", "r"); err == nil || !strings.Contains(err.Error(), "exceeds 16 bytes") {
		t.Errorf("err = %v", err)
	}
}

func TestCreateMirror(t *testing.T) {
	var body map[string]any
	f := serve(t, "POST", "/api/v1/repos/o/r/push_mirrors", http.StatusOK, `{}`, &body)
	err := f.CreateMirror(context.Background(), "o", "r", forge.CreateMirrorOpts{Direction: forge.MirrorPush, URL: "https://x.test/o/r.git"})
	if err != nil {
		t.Fatal(err)
	}
	if body["remote_address"] != "https://x.test/o/r.git" {
		t.Errorf("request = %v", body)
	}
}
