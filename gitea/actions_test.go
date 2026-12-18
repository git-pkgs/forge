package gitea

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	forge "github.com/git-pkgs/forge"
)

func forgejoRun(id int, status, ref, workflow, user string) map[string]any {
	return map[string]any{
		"id":            id,
		"index_in_repo": id,
		"title":         "Fix build",
		"status":        status,
		"prettyref":     ref,
		"commit_sha":    "abc123",
		"event":         "push",
		"workflow_id":   workflow,
		"trigger_user":  map[string]any{"login": user},
		"created":       "2026-01-02T03:04:05Z",
		"started":       nil,
		"stopped":       nil,
	}
}

func serveRuns(t *testing.T, handler http.HandlerFunc) forge.CIService {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/o/r/actions/runs", handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New(srv.URL, "test-token", nil).CI()
}

func TestForgejoCIListRunsStatuses(t *testing.T) {
	tests := []struct {
		status     string
		want       forge.CIStatus
		conclusion forge.CIConclusion
	}{
		{"success", forge.CIStatusCompleted, forge.CIConclusionSuccess},
		{"failure", forge.CIStatusCompleted, forge.CIConclusionFailure},
		{"cancelled", forge.CIStatusCompleted, forge.CIConclusionCancelled},
		{"skipped", forge.CIStatusCompleted, forge.CIConclusionSkipped},
		{"waiting", forge.CIStatusQueued, ""},
		{"running", forge.CIStatusRunning, ""},
		{"blocked", forge.CIStatusQueued, ""},
		{"unknown", forge.CIStatusUnknown, ""},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
				assertEqual(t, "Authorization", "token test-token", r.Header.Get("Authorization"))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":   1,
					"workflow_runs": []any{forgejoRun(7, tt.status, "main", "ci.yml", "alice")},
				})
			})
			runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertEqualInt(t, "len(runs)", 1, len(runs))
			assertEqual(t, "Title", "Fix build", runs[0].Title)
			assertEqual(t, "Branch", "main", runs[0].Branch)
			assertEqual(t, "SHA", "abc123", runs[0].SHA)
			assertEqual(t, "Author", "alice", runs[0].Author.Login)
			assertEqual(t, "Status", string(tt.want), runs[0].Status)
			assertEqual(t, "Conclusion", string(tt.conclusion), runs[0].Conclusion)
			if runs[0].CreatedAt.IsZero() || runs[0].FinishedAt != nil {
				t.Errorf("CreatedAt = %v, FinishedAt = %v", runs[0].CreatedAt, runs[0].FinishedAt)
			}
		})
	}
}

// Forgejo has no actor parameter, and older releases ignore ref and
// workflow_id, so every filter has to hold without the server's help.
func TestForgejoCIListRunsFilters(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		assertEqual(t, "ref", "refs/heads/main", r.URL.Query().Get("ref"))
		assertEqual(t, "workflow_id", "ci.yml", r.URL.Query().Get("workflow_id"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count": 4,
			"workflow_runs": []any{
				forgejoRun(4, "success", "dev", "ci.yml", "alice"),
				forgejoRun(3, "success", "main", "release.yml", "alice"),
				forgejoRun(2, "success", "main", "ci.yml", "bob"),
				forgejoRun(1, "success", "main", "ci.yml", "Alice"),
			},
		})
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{
		Branch: "main", Workflow: "ci.yml", User: "alice",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != 1 {
		t.Errorf("want only run 1, got %+v", runs)
	}
}

// A server may return fewer runs per page than asked for.
func TestForgejoCIListRunsClampedPages(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		runs := []any{}
		if page <= 3 {
			runs = append(runs, forgejoRun(page, "success", "main", "ci.yml", "alice"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 3, "workflow_runs": runs})
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertEqualInt(t, "len(runs)", 3, len(runs))

	runs, err = ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{Limit: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertEqualInt(t, "len(runs) with limit", 2, len(runs))
}

func TestGiteaCIListRunsErrors(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"token lacks scope"}`))
	})
	_, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{})
	if !errors.Is(err, forge.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	assertEqual(t, "error", "list workflow runs: 403 Forbidden: token lacks scope", err.Error())

	if _, err := ci.ListRuns(context.Background(), "..", "r", forge.ListCIRunOpts{}); err == nil {
		t.Error("expected an error for owner ..")
	}
}

// Gitea filters on the server, so its runs must pass the filters Forgejo needs.
func TestGiteaCIListRunsKeepsFilteredRuns(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"total_count":1,"workflow_runs":[{"id":5,"head_branch":"main","actor":{"login":"alice"}}]}`))
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{Branch: "main", User: "alice", Workflow: "ci.yml"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != 5 {
		t.Errorf("want run 5, got %+v", runs)
	}
}

// Link headers decide the last page when the server clamps the page size and
// the listing starts past the first page.
func TestGiteaCIListRunsFollowsLink(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if page != "2" && page != "3" {
			t.Errorf("unexpected page %s", page)
		}
		link := `<https://x.test/?page=1>; rel="first"`
		if page == "2" {
			link += `,<https://x.test/?page=3>; rel="next"`
		}
		w.Header().Set("Link", link)
		_, _ = w.Write([]byte(`{"total_count":3,"workflow_runs":[{"id":` + page + `}]}`))
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{Page: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(runs) != 2 || runs[0].ID != 2 || runs[1].ID != 3 {
		t.Errorf("want runs 2 and 3, got %+v", runs)
	}
}

// Without Link headers the total can't end a listing that starts past page 1.
func TestForgejoCIListRunsStartPage(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		assertEqual(t, "page", "2", r.URL.Query().Get("page"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count": 51, "workflow_runs": []any{forgejoRun(1, "success", "main", "ci.yml", "alice")},
		})
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{Page: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertEqualInt(t, "len(runs)", 1, len(runs))
}

func TestForgejoCIListRunsSearchIsCapped(t *testing.T) {
	for name, opts := range map[string]forge.ListCIRunOpts{
		"branch":   {Branch: "rare", Limit: 20},
		"sha":      {SHA: "def456", Limit: 20},
		"workflow": {Workflow: "rare.yml", Limit: 20},
		"user":     {User: "alice", Limit: 20},
		"no limit": {Branch: "rare"},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			ci := serveRuns(t, func(w http.ResponseWriter, _ *http.Request) {
				requests++
				runs := make([]any, defaultPageSize)
				for i := range runs {
					runs[i] = forgejoRun(i+1, "success", "main", "ci.yml", "bob")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 100000, "workflow_runs": runs})
			})
			runs, err := ci.ListRuns(context.Background(), "o", "r", opts)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertEqualInt(t, "len(runs)", 0, len(runs))
			assertEqualInt(t, "requests", maxFilteredRuns/defaultPageSize, requests)
		})
	}
}

// A match past the cap on the last page searched is left out.
func TestForgejoCIListRunsCapIsExact(t *testing.T) {
	const perPage = 30
	requests := 0
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		runs := make([]any, perPage)
		for i := range runs {
			rank := (page-1)*perPage + i + 1
			user := "bob"
			if rank == maxFilteredRuns+1 {
				user = "alice"
			}
			runs[i] = forgejoRun(rank, "success", "main", "ci.yml", user)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 100000, "workflow_runs": runs})
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{User: "alice", Limit: 1, PerPage: perPage})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertEqualInt(t, "len(runs)", 0, len(runs))
	assertEqualInt(t, "requests", (maxFilteredRuns+perPage-1)/perPage, requests)
}

// Forgejo stores a pull_request run under the pull request's ref, so only the
// SHA finds it.
func TestForgejoCIListRunsBySHA(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		assertEqual(t, "head_sha", "def456", q.Get("head_sha"))
		assertEqual(t, "ref", "", q.Get("ref"))
		assertEqual(t, "branch", "", q.Get("branch"))
		pr := forgejoRun(2, "success", "#12", "ci.yml", "alice")
		pr["commit_sha"] = "def456"
		pr["event"] = "pull_request"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count":   2,
			"workflow_runs": []any{pr, forgejoRun(1, "success", "feature", "ci.yml", "alice")},
		})
	})
	runs, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{Branch: "feature", SHA: "def456", Limit: 20})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != 2 || runs[0].Branch != "#12" {
		t.Errorf("want only run 2 on #12, got %+v", runs)
	}
}

func TestGiteaCIListRunsRejectsLargeResponses(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"workflow_runs":[],"pad":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", maxActionsResponseBytes)))
		_, _ = w.Write([]byte(`"}`))
	})
	_, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("want a size error, got %v", err)
	}
}

func TestActionTime(t *testing.T) {
	if actionTime(time.Time{}) != nil || actionTime(time.Unix(0, 0)) != nil {
		t.Error("want nil for unset times")
	}
	if got := actionTime(time.Unix(1, 0)); got == nil || got.Unix() != 1 {
		t.Errorf("got %v", got)
	}
}

func TestForgejoCIListRunsWorkflowName(t *testing.T) {
	ci := serveRuns(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("workflow_id") {
			t.Error("a workflow name was sent as workflow_id")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count": 1, "workflow_runs": []any{forgejoRun(1, "success", "main", "ci.yml", "alice")},
		})
	})
	_, err := ci.ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{Workflow: "CI"})
	if err == nil || !strings.Contains(err.Error(), "file name") {
		t.Errorf("err = %v", err)
	}
}

func TestGiteaCIListRunsRejectsIncompleteResponses(t *testing.T) {
	const runs = `{"total_count":0,"workflow_runs":[]}`
	for name, handler := range map[string]http.HandlerFunc{
		"cut off": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte(runs))
		},
		"not OK": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusMultipleChoices)
			_, _ = w.Write([]byte(runs))
		},
	} {
		if _, err := serveRuns(t, handler).ListRuns(context.Background(), "o", "r", forge.ListCIRunOpts{}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLastRunPageLink(t *testing.T) {
	for link, want := range map[string]bool{
		`<https://x.test/?page=2>; rel="next"`:                                       false,
		`<https://x.test/?page=2>; rel=next`:                                         false,
		`<https://x.test/?page=1>; rel="prev",<https://x.test/?next=1>; rel="first"`: true,
	} {
		if got := lastRunPage(http.Header{"Link": {link}}, 50, 50, -1, 0); got != want {
			t.Errorf("lastRunPage with %s = %v, want %v", link, got, want)
		}
	}
}

func TestGiteaCIGetRunListsAllJobs(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/o/r/actions/runs/1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":1}`))
	})
	mux.HandleFunc("GET /api/v1/repos/o/r/actions/runs/1/jobs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"total_count":2,"jobs":[{"id":` + r.URL.Query().Get("page") + `}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	run, err := New(srv.URL, "", nil).CI().GetRun(context.Background(), "o", "r", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(run.Jobs) != 2 || run.Jobs[0].ID != 1 || run.Jobs[1].ID != 2 {
		t.Errorf("want jobs 1 and 2, got %+v", run.Jobs)
	}
}

func TestGiteaCIGetRunJobErrors(t *testing.T) {
	serve := func(t *testing.T, jobs http.HandlerFunc) forge.CIService {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v1/repos/o/r/actions/runs/1", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"id":1}`))
		})
		mux.HandleFunc("GET /api/v1/repos/o/r/actions/runs/1/jobs", jobs)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return New(srv.URL, "", nil).CI()
	}

	t.Run("no jobs endpoint", func(t *testing.T) {
		ci := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
		run, err := ci.GetRun(context.Background(), "o", "r", 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertEqualInt(t, "len(jobs)", 0, len(run.Jobs))
	})

	t.Run("failure on page 2", func(t *testing.T) {
		ci := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") != "1" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"total_count":2,"jobs":[{"id":1}]}`))
		})
		if _, err := ci.GetRun(context.Background(), "o", "r", 1); err == nil {
			t.Fatal("expected an error")
		}
	})
}
