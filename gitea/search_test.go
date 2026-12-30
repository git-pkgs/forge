package gitea

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	forge "github.com/git-pkgs/forge"
)

func TestGiteaSearchReposSort(t *testing.T) {
	tests := []struct {
		name, sort, order   string
		wantSort, wantOrder string
	}{
		{name: "unsorted"},
		{name: "defaults to descending", sort: "stars", wantSort: "stars", wantOrder: "desc"},
		{name: "ascending", sort: "updated", order: "asc", wantSort: "updated", wantOrder: "asc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertEqual(t, "sort", tt.wantSort, r.URL.Query().Get("sort"))
				assertEqual(t, "order", tt.wantOrder, r.URL.Query().Get("order"))
				_, _ = w.Write([]byte(`{"ok":true,"data":[]}`))
			}))
			defer srv.Close()

			_, err := New(srv.URL, "", nil).Repos().Search(context.Background(), forge.SearchRepoOpts{Query: "x", Sort: tt.sort, Order: tt.order})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
