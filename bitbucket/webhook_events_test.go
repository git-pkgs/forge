package bitbucket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	forge "github.com/git-pkgs/forge"
)

const testWebhookSecret = "s3cret"

func signBitbucketPayload(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newBitbucketWebhookRequest(eventKey, payload string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Event-Key", eventKey)
	r.Header.Set("X-Hook-UUID", "{9c4a3f5e-1b2d-4e6f-8a7b-0c1d2e3f4a5b}")
	r.Header.Set("X-Request-UUID", "{d2f1c0b9-a8e7-4d6c-b5a4-938271605f4e}")
	r.Header.Set("X-Attempt-Number", "1")
	r.Header.Set("X-Hub-Signature", signBitbucketPayload(payload, testWebhookSecret))
	return r
}

func parseBitbucketTestEvent(t *testing.T, eventKey, payload string) *forge.WebhookEvent {
	t.Helper()
	ev, err := ParseWebhook(newBitbucketWebhookRequest(eventKey, payload), testWebhookSecret)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return ev
}

// Payload pieces shaped like Bitbucket's documented entities. Users have no
// username and the repository has no slug.
const (
	bbHookActorJSON = `"actor": {"type": "user", "display_name": "Alice Example", "nickname": "alice",
		"uuid": "{6a46573a-ae20-4499-b05d-f37574f3ba52}", "account_id": "557058:abc",
		"links": {"html": {"href": "https://bitbucket.org/%7B6a46573a-ae20-4499-b05d-f37574f3ba52%7D/"},
			"avatar": {"href": "https://avatar.example/alice.png"}}}`

	bbHookRepoJSON = `"repository": {"type": "repository", "name": "Hello World", "full_name": "acme/hello",
		"uuid": "{673a6070-3421-46c9-9d48-90745f7bfe8e}", "is_private": true, "scm": "git",
		"website": "https://hello.example", "workspace": {"type": "workspace", "slug": "acme", "name": "Acme"},
		"links": {"html": {"href": "https://bitbucket.org/acme/hello"}, "avatar": {"href": "https://bitbucket.org/acme/hello/avatar"}}}`

	bbHookPRJSON = `"pullrequest": {"id": 42, "title": "Add feature", "description": "Details", "state": "OPEN",
		"author": {"type": "user", "display_name": "Bob Example", "nickname": "bob", "uuid": "{11111111-2222-3333-4444-555555555555}"},
		"source": {"branch": {"name": "feature"}, "commit": {"hash": "d3022fc0ca3d"}, "repository": {"full_name": "acme/hello"}},
		"destination": {"branch": {"name": "main"}, "commit": {"hash": "ce5965ddd289"}, "repository": {"full_name": "acme/hello"}},
		"reviewers": [{"type": "user", "nickname": "carol", "uuid": "{22222222-3333-4444-5555-666666666666}"}],
		"links": {"html": {"href": "https://bitbucket.org/acme/hello/pull-requests/42"}},
		"created_on": "2024-01-15T10:00:00.123456+00:00", "updated_on": "2024-01-15T11:00:00.654321+00:00"}`
)

func bbHookPRWithState(state string) string {
	return strings.Replace(bbHookPRJSON, `"state": "OPEN"`, `"state": "`+state+`"`, 1)
}

func TestBitbucketParseWebhookSignature(t *testing.T) {
	payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, "push": {"changes": []}}`
	tests := []struct {
		name      string
		mutate    func(*http.Request)
		secret    string
		wantValid bool
	}{
		{"valid", func(*http.Request) {}, testWebhookSecret, true},
		{"wrong secret", func(*http.Request) {}, "other", false},
		{"missing signature", func(r *http.Request) { r.Header.Del("X-Hub-Signature") }, testWebhookSecret, false},
		{"signature over another body", func(r *http.Request) {
			r.Header.Set("X-Hub-Signature", signBitbucketPayload(payload+" ", testWebhookSecret))
		}, testWebhookSecret, false},
		{"unsupported method", func(r *http.Request) {
			r.Header.Set("X-Hub-Signature", strings.Replace(r.Header.Get("X-Hub-Signature"), "sha256=", "sha512=", 1))
		}, testWebhookSecret, false},
		{"no secret skips verification", func(r *http.Request) { r.Header.Del("X-Hub-Signature") }, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newBitbucketWebhookRequest("repo:push", payload)
			tt.mutate(r)
			_, err := ParseWebhook(r, tt.secret)
			if tt.wantValid {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, forge.ErrInvalidWebhookSignature) {
				t.Fatalf("expected ErrInvalidWebhookSignature, got %v", err)
			}
		})
	}
}

func TestBitbucketParseWebhookPush(t *testing.T) {
	payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, "push": {"changes": [{
		"new": {"type": "branch", "name": "main", "target": {"type": "commit", "hash": "709d658dc5b6d6afcd46049c2f332ee3f515a67d"}},
		"old": {"type": "branch", "name": "main", "target": {"type": "commit", "hash": "1e65c05c1d5171631d92438a13901ca7dae9618c"}},
		"created": false, "forced": false, "closed": false, "truncated": false,
		"commits": [{"type": "commit", "hash": "709d658dc5b6d6afcd46049c2f332ee3f515a67d", "message": "Fix bug\n",
			"date": "2024-01-15T12:00:00+02:00", "author": {"type": "author", "raw": "Alice Example <alice@example.com>"},
			"links": {"html": {"href": "https://bitbucket.org/acme/hello/commits/709d658dc5b6d6afcd46049c2f332ee3f515a67d"}}}]}]}}`
	event := parseBitbucketTestEvent(t, "repo:push", payload)

	assertEqual(t, "Type", "push", event.Type)
	assertEqual(t, "Action", "", event.Action)
	assertEqual(t, "DeliveryID", "{d2f1c0b9-a8e7-4d6c-b5a4-938271605f4e}", event.DeliveryID)
	if event.Repository == nil {
		t.Fatal("Repository is nil")
	}
	assertEqual(t, "Repository.FullName", "acme/hello", event.Repository.FullName)
	assertEqual(t, "Repository.Owner", "acme", event.Repository.Owner)
	assertEqual(t, "Repository.Name", "hello", event.Repository.Name)
	assertEqual(t, "Repository.HTMLURL", "https://bitbucket.org/acme/hello", event.Repository.HTMLURL)
	assertEqual(t, "Repository.Homepage", "https://hello.example", event.Repository.Homepage)
	assertEqualBool(t, "Repository.Private", true, event.Repository.Private)
	if event.Sender == nil {
		t.Fatal("Sender is nil")
	}
	assertEqual(t, "Sender.Login", "alice", event.Sender.Login)
	assertEqual(t, "Sender.Name", "Alice Example", event.Sender.Name)
	assertEqual(t, "Sender.AvatarURL", "https://avatar.example/alice.png", event.Sender.AvatarURL)

	push := event.Push
	if push == nil {
		t.Fatal("Push is nil")
	}
	assertEqual(t, "Push.Ref", "refs/heads/main", push.Ref)
	assertEqual(t, "Push.Before", "1e65c05c1d5171631d92438a13901ca7dae9618c", push.Before)
	assertEqual(t, "Push.After", "709d658dc5b6d6afcd46049c2f332ee3f515a67d", push.After)
	assertEqualBool(t, "Push.Created", false, push.Created)
	assertEqualBool(t, "Push.Deleted", false, push.Deleted)
	if len(push.Commits) != 1 {
		t.Fatalf("got %d commits, want 1", len(push.Commits))
	}
	c := push.Commits[0]
	assertEqual(t, "Commit.SHA", "709d658dc5b6d6afcd46049c2f332ee3f515a67d", c.SHA)
	assertEqual(t, "Commit.Message", "Fix bug\n", c.Message)
	assertEqual(t, "Commit.URL", "https://bitbucket.org/acme/hello/commits/709d658dc5b6d6afcd46049c2f332ee3f515a67d", c.URL)
	assertEqual(t, "Commit.AuthorName", "Alice Example", c.AuthorName)
	assertEqual(t, "Commit.AuthorEmail", "alice@example.com", c.AuthorEmail)
	if !c.Timestamp.Equal(time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("Commit.Timestamp = %v", c.Timestamp)
	}
}

func TestBitbucketParseWebhookPushRefChanges(t *testing.T) {
	tests := []struct {
		name        string
		change      string
		wantRef     string
		wantBefore  string
		wantAfter   string
		wantCreated bool
		wantDeleted bool
	}{
		{
			name: "tag created",
			change: `{"new": {"type": "tag", "name": "v1.0.0", "target": {"hash": "709d658dc5b6d6afcd46049c2f332ee3f515a67d"}},
				"old": null, "created": true, "closed": false}`,
			wantRef:     "refs/tags/v1.0.0",
			wantBefore:  zeroSHA,
			wantAfter:   "709d658dc5b6d6afcd46049c2f332ee3f515a67d",
			wantCreated: true,
		},
		{
			name: "annotated tag deleted",
			change: `{"new": null, "old": {"type": "annotated_tag", "name": "v0.9.0", "target": {"hash": "1e65c05c1d5171631d92438a13901ca7dae9618c"}},
				"created": false, "closed": true}`,
			wantRef:     "refs/tags/v0.9.0",
			wantBefore:  "1e65c05c1d5171631d92438a13901ca7dae9618c",
			wantAfter:   zeroSHA,
			wantDeleted: true,
		},
		{
			name: "branch deleted",
			change: `{"new": null, "old": {"type": "branch", "name": "feature/login", "target": {"hash": "1e65c05c1d5171631d92438a13901ca7dae9618c"}},
				"created": false, "closed": true}`,
			wantRef:     "refs/heads/feature/login",
			wantBefore:  "1e65c05c1d5171631d92438a13901ca7dae9618c",
			wantAfter:   zeroSHA,
			wantDeleted: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, "push": {"changes": [` + tt.change + `]}}`
			push := parseBitbucketTestEvent(t, "repo:push", payload).Push
			if push == nil {
				t.Fatal("Push is nil")
			}
			assertEqual(t, "Ref", tt.wantRef, push.Ref)
			assertEqual(t, "Before", tt.wantBefore, push.Before)
			assertEqual(t, "After", tt.wantAfter, push.After)
			assertEqualBool(t, "Created", tt.wantCreated, push.Created)
			assertEqualBool(t, "Deleted", tt.wantDeleted, push.Deleted)
		})
	}
}

func TestBitbucketParseWebhookPushSeveralRefs(t *testing.T) {
	payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, "push": {"changes": [
		{"new": {"type": "branch", "name": "main", "target": {"hash": "709d658dc5b6d6afcd46049c2f332ee3f515a67d"}},
			"old": {"type": "branch", "name": "main", "target": {"hash": "1e65c05c1d5171631d92438a13901ca7dae9618c"}}},
		{"new": {"type": "tag", "name": "v1.0.0", "target": {"hash": "709d658dc5b6d6afcd46049c2f332ee3f515a67d"}},
			"old": null, "created": true}]}}`
	event := parseBitbucketTestEvent(t, "repo:push", payload)

	if event.Push == nil || event.Push.Ref != "refs/heads/main" {
		t.Fatalf("Push = %+v, want the first change", event.Push)
	}
	if !strings.Contains(string(event.Payload), "v1.0.0") {
		t.Error("Payload does not hold the other changes")
	}
}

func TestBitbucketParseWebhookPullRequest(t *testing.T) {
	tests := []struct {
		eventKey   string
		state      string
		wantAction string
		wantState  forge.PRStatus
		wantMerged bool
	}{
		{"pullrequest:created", "OPEN", "opened", forge.PRStatusOpen, false},
		{"pullrequest:updated", "OPEN", "updated", forge.PRStatusOpen, false},
		{"pullrequest:fulfilled", "MERGED", "closed", forge.PRStatusMerged, true},
		{"pullrequest:rejected", "DECLINED", "closed", forge.PRStatusClosed, false},
	}
	for _, tt := range tests {
		t.Run(tt.eventKey, func(t *testing.T) {
			payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, ` + bbHookPRWithState(tt.state) + `}`
			event := parseBitbucketTestEvent(t, tt.eventKey, payload)

			assertEqual(t, "Type", "pull_request", event.Type)
			assertEqual(t, "Action", tt.wantAction, event.Action)
			pr := event.PullRequest
			if pr == nil {
				t.Fatal("PullRequest is nil")
			}
			assertEqualInt(t, "Number", 42, pr.Number)
			assertEqual(t, "Title", "Add feature", pr.Title)
			assertEqual(t, "Body", "Details", pr.Body)
			assertEqual(t, "State", string(tt.wantState), pr.State)
			assertEqualBool(t, "Merged", tt.wantMerged, pr.Merged)
			assertEqualBool(t, "Draft", false, pr.Draft)
			assertEqual(t, "Head.Ref", "feature", pr.Head.Ref)
			assertEqual(t, "Head.SHA", "d3022fc0ca3d", pr.Head.SHA)
			assertEqual(t, "Base.Ref", "main", pr.Base.Ref)
			assertEqual(t, "Author.Login", "bob", pr.Author.Login)
			assertEqual(t, "HTMLURL", "https://bitbucket.org/acme/hello/pull-requests/42", pr.HTMLURL)
			if len(pr.Reviewers) != 1 || pr.Reviewers[0].Login != "carol" {
				t.Errorf("Reviewers = %+v", pr.Reviewers)
			}
			if pr.Head.Fork != nil {
				t.Errorf("Head.Fork = %+v, want nil for a same-repository pull request", pr.Head.Fork)
			}
		})
	}
}

func TestBitbucketParseWebhookDraftPullRequest(t *testing.T) {
	pr := strings.Replace(bbHookPRJSON, `"state": "OPEN"`, `"state": "OPEN", "draft": true`, 1)
	event := parseBitbucketTestEvent(t, "pullrequest:created", `{`+bbHookActorJSON+`, `+bbHookRepoJSON+`, `+pr+`}`)
	if event.PullRequest == nil || !event.PullRequest.Draft {
		t.Errorf("PullRequest = %+v, want a draft", event.PullRequest)
	}
}

func TestBitbucketParseWebhookReview(t *testing.T) {
	tests := map[string]string{
		"pullrequest:approved":                "approved",
		"pullrequest:unapproved":              "unapproved",
		"pullrequest:changes_request_created": "changes_request_created",
		"pullrequest:changes_request_removed": "changes_request_removed",
	}
	for eventKey, wantAction := range tests {
		t.Run(eventKey, func(t *testing.T) {
			payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, ` + bbHookPRJSON + `,
				"approval": {"date": "2024-01-15T12:00:00+00:00", "user": {"nickname": "alice"}}}`
			event := parseBitbucketTestEvent(t, eventKey, payload)

			assertEqual(t, "Type", "pull_request_review", event.Type)
			assertEqual(t, "Action", wantAction, event.Action)
			if event.PullRequest == nil || event.PullRequest.Number != 42 {
				t.Errorf("PullRequest = %+v", event.PullRequest)
			}
			if event.Sender == nil || event.Sender.Login != "alice" {
				t.Errorf("Sender = %+v", event.Sender)
			}
		})
	}
}

func TestBitbucketParseWebhookPullRequestComment(t *testing.T) {
	tests := map[string]string{
		"pullrequest:comment_created":  "created",
		"pullrequest:comment_updated":  "edited",
		"pullrequest:comment_deleted":  "deleted",
		"pullrequest:comment_resolved": "resolved",
		"pullrequest:comment_reopened": "reopened",
	}
	for eventKey, wantAction := range tests {
		t.Run(eventKey, func(t *testing.T) {
			payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, ` + bbHookPRJSON + `,
				"comment": {"id": 17, "parent": {"id": 16}, "content": {"raw": "Looks good", "markup": "markdown", "html": "<p>Looks good</p>"},
					"inline": {"path": "README.md", "from": null, "to": 10},
					"user": {"type": "user", "display_name": "Alice Example", "nickname": "alice"},
					"links": {"html": {"href": "https://bitbucket.org/acme/hello/pull-requests/42#comment-17"}},
					"created_on": "2024-01-15T12:00:00.982346+00:00", "updated_on": "2024-01-15T12:00:00.983730+00:00"}}`
			event := parseBitbucketTestEvent(t, eventKey, payload)

			assertEqual(t, "Type", "issue_comment", event.Type)
			assertEqual(t, "Action", wantAction, event.Action)
			if event.Issue != nil {
				t.Errorf("Issue = %+v, want nil", event.Issue)
			}
			if event.PullRequest == nil || event.PullRequest.Number != 42 {
				t.Fatalf("PullRequest = %+v", event.PullRequest)
			}
			comment := event.Comment
			if comment == nil {
				t.Fatal("Comment is nil")
			}
			if comment.ID != 17 {
				t.Errorf("Comment.ID = %d, want 17", comment.ID)
			}
			assertEqual(t, "Comment.Body", "Looks good", comment.Body)
			assertEqual(t, "Comment.Author.Login", "alice", comment.Author.Login)
			assertEqual(t, "Comment.HTMLURL", "https://bitbucket.org/acme/hello/pull-requests/42#comment-17", comment.HTMLURL)
			if comment.CreatedAt.IsZero() {
				t.Error("Comment.CreatedAt is zero")
			}
		})
	}
}

func TestBitbucketParseWebhookCommitComment(t *testing.T) {
	payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `,
		"comment": {"id": 5, "content": {"raw": "Nice"}, "user": {"nickname": "alice"}},
		"commit": {"hash": "d3022fc0ca3d65c7f6654eea129d6bf0cf0ee08e"}}`
	event := parseBitbucketTestEvent(t, "repo:commit_comment_created", payload)

	assertEqual(t, "Type", "commit_comment", event.Type)
	assertEqual(t, "Action", "created", event.Action)
	if event.Comment == nil || event.Comment.Body != "Nice" || event.Comment.Author.Login != "alice" {
		t.Errorf("Comment = %+v", event.Comment)
	}
	if event.PullRequest != nil {
		t.Errorf("PullRequest = %+v, want nil", event.PullRequest)
	}
}

func TestBitbucketParseWebhookEventNames(t *testing.T) {
	tests := []struct {
		eventKey   string
		wantType   string
		wantAction string
	}{
		{"repo:fork", "fork", ""},
		{"repo:updated", "repository", "edited"},
		{"repo:transfer", "repository", "transferred"},
		{"repo:deleted", "repository", "deleted"},
		{"repo:commit_status_created", "status", "created"},
		{"repo:commit_status_updated", "status", "updated"},
		{"issue:created", "issue:created", ""},
		{"pipeline:span_created", "pipeline:span_created", ""},
	}
	for _, tt := range tests {
		t.Run(tt.eventKey, func(t *testing.T) {
			event := parseBitbucketTestEvent(t, tt.eventKey, `{`+bbHookActorJSON+`, `+bbHookRepoJSON+`}`)
			assertEqual(t, "Type", tt.wantType, event.Type)
			assertEqual(t, "Action", tt.wantAction, event.Action)
			if event.Repository == nil || event.Sender == nil {
				t.Errorf("Repository = %+v, Sender = %+v", event.Repository, event.Sender)
			}
			if event.Push != nil || event.PullRequest != nil || event.Comment != nil {
				t.Errorf("unexpected typed fields: Push = %+v, PullRequest = %+v, Comment = %+v", event.Push, event.PullRequest, event.Comment)
			}
		})
	}
}

func TestBitbucketParseWebhookErrors(t *testing.T) {
	r := newBitbucketWebhookRequest("repo:push", `{}`)
	r.Header.Del("X-Event-Key")
	if _, err := ParseWebhook(r, testWebhookSecret); err == nil {
		t.Error("expected error for missing event header")
	}

	if _, err := ParseWebhook(newBitbucketWebhookRequest("repo:push", `not json`), testWebhookSecret); err == nil {
		t.Error("expected error for invalid JSON")
	}

	r = httptest.NewRequest(http.MethodPost, "/hook", nil)
	r.Body = nil
	r.Header.Set("X-Event-Key", "repo:push")
	if _, err := ParseWebhook(r, ""); err == nil {
		t.Error("expected error for missing body")
	}
}

func TestBitbucketWebhookServiceParseEvent(t *testing.T) {
	f := New("", nil)
	payload := `{` + bbHookActorJSON + `, ` + bbHookRepoJSON + `, ` + bbHookPRJSON + `}`
	event, err := f.Webhooks().ParseEvent(newBitbucketWebhookRequest("pullrequest:created", payload), testWebhookSecret)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertEqual(t, "Type", "pull_request", event.Type)
	assertEqual(t, "Action", "opened", event.Action)
}
