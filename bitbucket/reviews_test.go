package bitbucket

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	forge "github.com/git-pkgs/forge"
)

const (
	reviewerUUID = "{0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0}"
	approverUUID = "{11111111-2222-3333-4444-555555555555}"
)

// reviewedPRJSON is a pull request with two reviewers, one of whom has
// approved, and a participant who only commented.
func reviewedPRJSON() map[string]any {
	reviewer := userJSON("cecic", "Caitlin Cecic", reviewerUUID)
	approver := userJSON("snigglypoof", "Dr Snigglypoof", approverUUID)
	return map[string]any{
		"id":        9,
		"title":     "Fix links",
		"state":     "OPEN",
		"reviewers": []any{reviewer, approver},
		"participants": []any{
			map[string]any{"role": "REVIEWER", "approved": false, "user": reviewer},
			map[string]any{"role": "PARTICIPANT", "approved": true, "user": userJSON("tkane", "Tom Kane", "{6a46573a-ae20-4499-b05d-f37574f3ba52}")},
			map[string]any{"role": "REVIEWER", "approved": true, "user": approver},
		},
	}
}

func TestBitbucketListReviews(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/tutorials/markdowndemo/pullrequests/9", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(reviewedPRJSON())
	})
	f, _ := newTestForge(t, mux)

	reviews, err := f.Reviews().List(context.Background(), "tutorials", "markdowndemo", 9, forge.ListReviewOpts{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(reviews) != 2 {
		t.Fatalf("got %d reviews, want 2", len(reviews))
	}
	assertEqual(t, "reviews[0].State", "commented", reviews[0].State)
	assertEqual(t, "reviews[0].Author.Login", "cecic", reviews[0].Author.Login)
	assertEqual(t, "reviews[0].Author.Name", "Caitlin Cecic", reviews[0].Author.Name)
	assertEqual(t, "reviews[1].State", "approved", reviews[1].State)
	assertEqual(t, "reviews[1].Author.Login", "snigglypoof", reviews[1].Author.Login)
}

// reviewerUpdateMux serves reviewedPRJSON and records the reviewers sent back
// with the update.
func reviewerUpdateMux(t *testing.T, got *[]map[string]string) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2.0/repositories/tutorials/markdowndemo/pullrequests/9", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(reviewedPRJSON())
	})
	mux.HandleFunc("PUT /2.0/repositories/tutorials/markdowndemo/pullrequests/9", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reviewers []map[string]string `json:"reviewers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding body: %v", err)
		}
		*got = body.Reviewers
		_ = json.NewEncoder(w).Encode(reviewedPRJSON())
	})
	return mux
}

func TestBitbucketRequestReviewersKeepsExistingReviewers(t *testing.T) {
	var got []map[string]string
	f, _ := newTestForge(t, reviewerUpdateMux(t, &got))

	// cecic is already a reviewer, by nickname, and so is the approver, by
	// UUID. Neither is added twice.
	newUUID := "{99999999-8888-7777-6666-555555555555}"
	err := f.Reviews().RequestReviewers(context.Background(), "tutorials", "markdowndemo", 9, []string{"cecic", approverUUID, newUUID, "newreviewer"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []map[string]string{
		{"uuid": reviewerUUID},
		{"uuid": approverUUID},
		{"uuid": newUUID},
		{"username": "newreviewer"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reviewers = %v, want %v", got, want)
	}
}

func TestBitbucketRemoveReviewers(t *testing.T) {
	tests := []struct {
		name   string
		remove string
	}{
		{"by nickname", "snigglypoof"},
		{"by UUID", approverUUID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []map[string]string
			f, _ := newTestForge(t, reviewerUpdateMux(t, &got))

			if err := f.Reviews().RemoveReviewers(context.Background(), "tutorials", "markdowndemo", 9, []string{tt.remove}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			want := []map[string]string{{"uuid": reviewerUUID}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("reviewers = %v, want %v", got, want)
			}
		})
	}
}

func TestBitbucketReviewerWithUsernameMatchesNickname(t *testing.T) {
	// A reviewer that still has a username can be named by it, by nickname
	// or by UUID.
	for _, name := range []string{"legacy", "alice", reviewerUUID} {
		t.Run(name, func(t *testing.T) {
			var got []map[string]string
			mux := http.NewServeMux()
			mux.HandleFunc("GET /2.0/repositories/tutorials/markdowndemo/pullrequests/9", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":        9,
					"reviewers": []any{map[string]any{"username": "legacy", "nickname": "alice", "uuid": reviewerUUID}},
				})
			})
			mux.HandleFunc("PUT /2.0/repositories/tutorials/markdowndemo/pullrequests/9", func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Reviewers []map[string]string `json:"reviewers"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decoding body: %v", err)
				}
				got = body.Reviewers
			})
			f, _ := newTestForge(t, mux)
			ctx := context.Background()

			if err := f.Reviews().RequestReviewers(ctx, "tutorials", "markdowndemo", 9, []string{name}); err != nil {
				t.Fatalf("RequestReviewers: %v", err)
			}
			if want := []map[string]string{{"uuid": reviewerUUID}}; !reflect.DeepEqual(got, want) {
				t.Errorf("RequestReviewers sent %v, want %v", got, want)
			}

			if err := f.Reviews().RemoveReviewers(ctx, "tutorials", "markdowndemo", 9, []string{name}); err != nil {
				t.Fatalf("RemoveReviewers: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("RemoveReviewers sent %v, want no reviewers", got)
			}
		})
	}
}
