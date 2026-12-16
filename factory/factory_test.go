package factory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/git-pkgs/forge"
)

type stubForge struct {
	forges.Forge
}

// recordingTransport answers every request with a 404 and records the
// Authorization header sent to each host.
type recordingTransport struct {
	mu   sync.Mutex
	auth map[string]string
}

func (rt *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.auth == nil {
		rt.auth = make(map[string]string)
	}
	rt.auth[req.URL.Host] = req.Header.Get("Authorization")
	return &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     make(http.Header),
		Body:       http.NoBody,
		Request:    req,
	}, nil
}

// giteaTransport answers like a Gitea instance on every host and records each
// request's URL and Authorization header.
type giteaTransport struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

type recordedRequest struct {
	url  string
	auth string
}

func (rt *giteaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.reqs = append(rt.reqs, recordedRequest{url: req.URL.String(), auth: req.Header.Get("Authorization")})
	rt.mu.Unlock()
	body := `{"full_name":"owner/repo","name":"repo","owner":{"login":"owner"}}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"X-Gitea-Version": []string{"1.22.0"},
			"Content-Type":    []string{"application/json"},
		},
		Body:    io.NopCloser(strings.NewReader(body)),
		Request: req,
	}, nil
}

func TestNewClientRegistersDefaultForges(t *testing.T) {
	c := NewClient()
	for domain, wantAPI := range map[string]string{
		"github.com":     "https://api.github.com",
		"gitlab.com":     "https://gitlab.com/api/v4",
		"codeberg.org":   "https://codeberg.org/api/v1",
		"codefloe.com":   "https://codefloe.com/api/v1",
		"bitbucket.org":  "https://api.bitbucket.org/2.0",
		"tangled.org":    "https://tangled.org/xrpc",
		"upstream.codes": "https://upstream.codes/api/v3",
	} {
		f, err := c.ForgeFor(domain)
		if err != nil {
			t.Errorf("ForgeFor(%q): %v", domain, err)
			continue
		}
		provider, ok := f.(forges.APIBaseURLProvider)
		if !ok {
			t.Errorf("forge for %q does not expose its API URL", domain)
			continue
		}
		if got := provider.APIBaseURL(); got != wantAPI {
			t.Errorf("API URL for %q = %q, want %q", domain, got, wantAPI)
		}
	}
}

func TestNewClientResolvesUpstreamGitHosts(t *testing.T) {
	rt := &recordingTransport{}
	c := NewClient(forges.WithHTTPClient(&http.Client{Transport: rt}))
	want, err := c.ForgeFor("upstream.codes")
	if err != nil {
		t.Fatalf("ForgeFor: %v", err)
	}

	for _, repoURL := range []string{
		"https://git.coline.app/owner/project.git",
		"git@ssh.git.coline.app:owner/project.git",
	} {
		f, owner, repo, err := c.ForgeForURL(context.Background(), repoURL)
		if err != nil {
			t.Errorf("ForgeForURL(%q): %v", repoURL, err)
			continue
		}
		if f != want {
			t.Errorf("ForgeForURL(%q) returned %T, want the upstream.codes forge", repoURL, f)
		}
		if owner != "owner" || repo != "project" {
			t.Errorf("ForgeForURL(%q) owner/repo = %q/%q", repoURL, owner, repo)
		}
	}
	if len(rt.auth) != 0 {
		t.Errorf("requests sent to %v, want no detection probe", rt.auth)
	}
}

func TestNewClientKeepsRegisteredHostAlias(t *testing.T) {
	c := NewClient(forges.WithHostAlias("git.coline.app", "github.com"))
	want, err := c.ForgeFor("github.com")
	if err != nil {
		t.Fatalf("ForgeFor: %v", err)
	}
	f, _, _, err := c.ForgeForURL(context.Background(), "https://git.coline.app/owner/project")
	if err != nil {
		t.Fatalf("ForgeForURL: %v", err)
	}
	if f != want {
		t.Errorf("ForgeForURL returned %T, want the github.com forge", f)
	}
}

func TestNewClientKeepsForgeRegisteredForAliasHost(t *testing.T) {
	want := &stubForge{}
	c := NewClient(forges.WithForge("git.coline.app", want))
	f, _, _, err := c.ForgeForURL(context.Background(), "https://git.coline.app/owner/project")
	if err != nil {
		t.Fatalf("ForgeForURL: %v", err)
	}
	if f != forges.Forge(want) {
		t.Errorf("ForgeForURL returned %T, want the forge registered for git.coline.app", f)
	}
}

func TestNewClientAppliesOptionsToDefaultForges(t *testing.T) {
	rt := &recordingTransport{}
	c := NewClient(
		forges.WithHTTPClient(&http.Client{Transport: rt}),
		forges.WithToken("codeberg.org", "secret"),
	)

	f, owner, repo, err := c.ForgeForURL(context.Background(), "https://codeberg.org/owner/repo")
	if err != nil {
		t.Fatalf("ForgeForURL: %v", err)
	}
	if owner != "owner" || repo != "repo" {
		t.Errorf("owner/repo = %q/%q", owner, repo)
	}
	if _, err := f.Repos().Get(context.Background(), owner, repo); err == nil {
		t.Fatal("expected not found error from recording transport")
	}
	if got := rt.auth["codeberg.org"]; got != "token secret" {
		t.Errorf("Authorization = %q, want the configured token", got)
	}
}

func TestNewClientKeepsRegisteredForge(t *testing.T) {
	want := &stubForge{}
	c := NewClient(forges.WithForge("github.com", want))
	got, err := c.ForgeFor("github.com")
	if err != nil {
		t.Fatalf("ForgeFor: %v", err)
	}
	if got != forges.Forge(want) {
		t.Errorf("ForgeFor returned %T, want the registered forge", got)
	}
}

func TestForgeForURLMatchesDefaultForgeCaseInsensitively(t *testing.T) {
	rt := &recordingTransport{}
	c := NewClient(forges.WithHTTPClient(&http.Client{Transport: rt}))

	f, owner, repo, err := c.ForgeForURL(context.Background(), "https://GitHub.com/owner/repo")
	if err != nil {
		t.Fatalf("ForgeForURL: %v", err)
	}
	if owner != "owner" || repo != "repo" {
		t.Errorf("owner/repo = %q/%q", owner, repo)
	}
	want, err := c.ForgeFor("github.com")
	if err != nil {
		t.Fatalf("ForgeFor: %v", err)
	}
	if f != want {
		t.Errorf("ForgeForURL returned %T, want the default github.com forge", f)
	}
	if len(rt.auth) != 0 {
		t.Errorf("requests sent to %v, want no detection probe", rt.auth)
	}
}

func TestDefaultForgesAskForEachToken(t *testing.T) {
	var asked []string
	defaults := DefaultForges(func(domain string) string {
		asked = append(asked, domain)
		return ""
	}, nil)
	if len(asked) != len(defaults) {
		t.Errorf("asked for tokens for %v, want one per default forge (%d)", asked, len(defaults))
	}
	for _, domain := range asked {
		if defaults[domain] == nil {
			t.Errorf("no default forge for %q", domain)
		}
	}
}

func TestForgeForURLDetectsUnknownDomainOnce(t *testing.T) {
	var probes, apiCalls atomic.Int32
	var gotAuth atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			probes.Add(1)
			w.Header().Set("X-Forgejo-Version", "7.0.0")
			return
		}
		apiCalls.Add(1)
		gotAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"full_name": "owner/repo",
			"name":      "repo",
			"owner":     map[string]any{"login": "owner"},
		})
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")

	c := NewClient(forges.WithHTTPClient(srv.Client()), forges.WithToken(host, "secret"))
	ctx := context.Background()
	repoURL := srv.URL + "/owner/repo"

	if _, _, _, err := c.ForgeForURL(ctx, repoURL); err != nil {
		t.Fatalf("ForgeForURL: %v", err)
	}
	r, err := c.FetchRepository(ctx, repoURL)
	if err != nil {
		t.Fatalf("FetchRepository: %v", err)
	}
	if r.FullName != "owner/repo" {
		t.Errorf("FullName = %q", r.FullName)
	}
	if probes.Load() != 1 {
		t.Errorf("detection probes = %d, want 1", probes.Load())
	}
	if apiCalls.Load() == 0 {
		t.Error("expected the detected forge to reach the API")
	}
	if got := gotAuth.Load(); got != "token secret" {
		t.Errorf("Authorization = %q, want the configured token", got)
	}
	if _, err := c.ForgeFor(host); err != nil {
		t.Errorf("ForgeFor(%q) after detection: %v", host, err)
	}
}

func TestForgeForURLReportsUndetectedDomain(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()

	c := NewClient(forges.WithHTTPClient(srv.Client()))
	_, _, _, err := c.ForgeForURL(context.Background(), srv.URL+"/owner/repo")
	if err == nil || !strings.Contains(err.Error(), "could not detect forge type") {
		t.Fatalf("ForgeForURL error = %v, want a detection failure", err)
	}
}

func TestForgeForURLDetectsConcurrently(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Gitea-Version", "1.22.0")
	}))
	defer srv.Close()

	c := NewClient(forges.WithHTTPClient(srv.Client()))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, _, _, err := c.ForgeForURL(context.Background(), srv.URL+"/owner/repo"); err != nil {
				t.Errorf("ForgeForURL: %v", err)
			}
			_ = c.Tokens()
		})
	}
	wg.Wait()
}

func TestForgeForURLKeepsRegistrationMadeDuringDetection(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Gitea-Version", "1.22.0")
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")

	explicit := &stubForge{}
	var c *forges.Client
	detecting := Builders()
	detecting.Gitea = func(string, string, *http.Client) forges.Forge {
		// An explicit registration lands while detection is still building.
		stub := func(string, string, *http.Client) forges.Forge { return explicit }
		err := c.RegisterDomain(context.Background(), srv.URL, "explicit", forges.ForgeBuilders{Gitea: stub})
		if err != nil {
			t.Errorf("RegisterDomain: %v", err)
		}
		return &stubForge{}
	}
	c = forges.NewClient(forges.WithHTTPClient(srv.Client()), forges.WithDetection(detecting))

	if _, _, _, err := c.ForgeForURL(context.Background(), srv.URL+"/owner/repo"); err != nil {
		t.Fatalf("ForgeForURL: %v", err)
	}
	got, err := c.ForgeFor(host)
	if err != nil {
		t.Fatalf("ForgeFor: %v", err)
	}
	if got != forges.Forge(explicit) {
		t.Error("detection replaced a registration made while it was running")
	}
	if tok := c.Tokens()[host]; tok != "explicit" {
		t.Errorf("token = %q, want the explicit registration's", tok)
	}
}

func TestForgeForURLDetectsHTTPURLOverHTTPS(t *testing.T) {
	rt := &giteaTransport{}
	c := NewClient(
		forges.WithHTTPClient(&http.Client{Transport: rt}),
		forges.WithToken("git.example.com", "secret"),
	)
	ctx := context.Background()

	if _, err := c.FetchRepository(ctx, "http://git.example.com/owner/repo"); err != nil {
		t.Fatalf("FetchRepository over http URL: %v", err)
	}
	if _, err := c.FetchRepository(ctx, "https://git.example.com/owner/repo"); err != nil {
		t.Fatalf("FetchRepository over https URL: %v", err)
	}

	var sawToken bool
	for _, r := range rt.reqs {
		if !strings.HasPrefix(r.url, "https://") {
			t.Errorf("request to %q, want https", r.url)
		}
		if r.auth == "token secret" {
			sawToken = true
		}
	}
	if !sawToken {
		t.Error("expected the configured token on the https API requests")
	}

	f, err := c.ForgeFor("git.example.com")
	if err != nil {
		t.Fatalf("ForgeFor: %v", err)
	}
	provider, ok := f.(forges.APIBaseURLProvider)
	if !ok {
		t.Fatal("detected forge does not expose its API URL")
	}
	if got, want := provider.APIBaseURL(), "https://git.example.com/api/v1"; got != want {
		t.Errorf("API URL = %q, want %q", got, want)
	}
}

func TestNewClientWithCredentials(t *testing.T) {
	rt := &recordingTransport{}
	tokens := map[string]string{
		"github.com":     "gh-secret",
		"gitlab.com":     "gl-secret",
		"codeberg.org":   "cb-secret",
		"codefloe.com":   "cf-secret",
		"bitbucket.org":  "bb-secret",
		"tangled.org":    "tg-secret",
		"upstream.codes": "up-secret",
	}
	creds := forges.CredentialsFunc(func(req *http.Request) error {
		for domain, token := range tokens {
			bearer := forges.BearerToken(domain, forges.TokenSourceFunc(func(context.Context) (string, error) {
				return token, nil
			}))
			if err := bearer.Authenticate(req); err != nil {
				return err
			}
		}
		return nil
	})
	c := NewClient(forges.WithHTTPClient(forges.AuthHTTPClient(&http.Client{Transport: rt}, creds)))
	ctx := context.Background()

	for domain, token := range tokens {
		f, err := c.ForgeFor(domain)
		if err != nil {
			t.Fatalf("ForgeFor(%q): %v", domain, err)
		}
		_, _ = f.Repos().Get(ctx, "owner", "repo")
		apiHost := strings.TrimPrefix(f.(forges.APIBaseURLProvider).APIBaseURL(), "https://")
		apiHost, _, _ = strings.Cut(apiHost, "/")
		if got, want := rt.auth[apiHost], "Bearer "+token; got != want {
			t.Errorf("%s: Authorization sent to %s = %q, want %q", domain, apiHost, got, want)
		}
	}

	_, _, _, _ = c.ForgeForURL(ctx, "https://git.example.com/owner/repo")
	if got, ok := rt.auth["git.example.com"]; !ok || got != "" {
		t.Errorf("detection probe to git.example.com: sent = %v, Authorization = %q, want a probe without credentials", ok, got)
	}
}
