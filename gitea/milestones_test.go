package gitea

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	forge "github.com/git-pkgs/forge"
)

func TestGiteaNumericMilestonePrefersTitle(t *testing.T) {
	for name, tc := range map[string]struct {
		milestone string
		want      int64
	}{
		"title on second page wins over id": {"5", 9},
		"id without matching title":         {"6", 6},
	} {
		t.Run(name, func(t *testing.T) {
			var created struct {
				Milestone int64 `json:"milestone"`
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/version", giteaVersionHandler)
			mux.HandleFunc("GET /api/v1/repos/o/r/milestones", func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("state"); got != "all" {
					t.Errorf("state = %q, want all", got)
				}
				if r.URL.Query().Get("page") == "2" {
					_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 9, "title": "5"}})
					return
				}
				w.Header().Set("Link", `<http://`+r.Host+r.URL.Path+`?page=2>; rel="next"`)
				_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 5, "title": "v1"}, {"id": 6, "title": "v2"}})
			})
			// The server tries a numeric path segment as an ID first.
			mux.HandleFunc("GET /api/v1/repos/o/r/milestones/{id}", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": json.Number(r.PathValue("id")), "title": "by id"})
			})
			mux.HandleFunc("POST /api/v1/repos/o/r/issues", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&created)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"number": 1, "user": map[string]any{"login": "o"}})
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			_, err := New(srv.URL, "test-token", nil).Issues().Create(context.Background(), "o", "r",
				forge.CreateIssueOpts{Title: "x", Milestone: tc.milestone})
			if err != nil {
				t.Fatal(err)
			}
			if created.Milestone != tc.want {
				t.Errorf("milestone = %d, want %d", created.Milestone, tc.want)
			}
		})
	}
}
