package bitbucket

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	forge "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/hookutil"
)

// bbHookEvent is the normalized type and action for a Bitbucket event key.
type bbHookEvent struct {
	typ    string
	action string
}

// bitbucketDeliveryEvents maps the X-Event-Key header onto normalized event
// names. Bitbucket puts the action in the key, so it is mapped here too:
// GitHub's name where there is an equivalent and the key's own suffix
// otherwise. pullrequest:updated is sent both for edits and for new commits,
// so it keeps updated rather than claiming edited or synchronize. Keys not
// listed keep their name as the type.
var bitbucketDeliveryEvents = map[string]bbHookEvent{
	"repo:push":                           {"push", ""},
	"repo:fork":                           {"fork", ""},
	"repo:updated":                        {"repository", "edited"},
	"repo:transfer":                       {"repository", "transferred"},
	"repo:deleted":                        {"repository", "deleted"},
	"repo:commit_comment_created":         {"commit_comment", "created"},
	"repo:commit_status_created":          {"status", "created"},
	"repo:commit_status_updated":          {"status", "updated"},
	"pullrequest:created":                 {"pull_request", "opened"},
	"pullrequest:updated":                 {"pull_request", "updated"},
	"pullrequest:fulfilled":               {"pull_request", "closed"},
	"pullrequest:rejected":                {"pull_request", "closed"},
	"pullrequest:approved":                {"pull_request_review", "approved"},
	"pullrequest:unapproved":              {"pull_request_review", "unapproved"},
	"pullrequest:changes_request_created": {"pull_request_review", "changes_request_created"},
	"pullrequest:changes_request_removed": {"pull_request_review", "changes_request_removed"},
	"pullrequest:comment_created":         {"issue_comment", "created"},
	"pullrequest:comment_updated":         {"issue_comment", "edited"},
	"pullrequest:comment_deleted":         {"issue_comment", "deleted"},
	"pullrequest:comment_resolved":        {"issue_comment", "resolved"},
	"pullrequest:comment_reopened":        {"issue_comment", "reopened"},
}

// zeroSHA stands in for the missing side of a push that creates or deletes a
// ref, as the other forges send it.
const zeroSHA = "0000000000000000000000000000000000000000"

type bbHookRef struct {
	Type   string `json:"type"` // branch, tag or annotated_tag
	Name   string `json:"name"`
	Target struct {
		Hash string `json:"hash"`
	} `json:"target"`
}

type bbHookCommit struct {
	Hash    string `json:"hash"`
	Message string `json:"message"`
	Date    string `json:"date"`
	Author  struct {
		Raw string `json:"raw"` // "Name <email>"
	} `json:"author"`
	Links struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

type bbHookChange struct {
	New     *bbHookRef     `json:"new"`
	Old     *bbHookRef     `json:"old"`
	Created bool           `json:"created"`
	Closed  bool           `json:"closed"`
	Commits []bbHookCommit `json:"commits"`
}

// ParseWebhook verifies and parses a Bitbucket Cloud webhook delivery. When
// secret is non-empty the X-Hub-Signature header must hold the HMAC-SHA256 of
// the raw request body, which Bitbucket sends for webhooks that have a secret.
func ParseWebhook(r *http.Request, secret string) (*forge.WebhookEvent, error) {
	body, err := hookutil.ReadBody(r)
	if err != nil {
		return nil, fmt.Errorf("bitbucket: %w", err)
	}

	if secret != "" {
		signature := r.Header.Get("X-Hub-Signature")
		if signature == "" || !hookutil.ValidHMACSHA256(body, secret, signature) {
			return nil, forge.ErrInvalidWebhookSignature
		}
	}

	eventKey := r.Header.Get("X-Event-Key")
	if eventKey == "" {
		return nil, errors.New("bitbucket: webhook request has no X-Event-Key header")
	}

	return parseBitbucketEvent(eventKey, r.Header.Get("X-Request-UUID"), body)
}

func parseBitbucketEvent(eventKey, deliveryID string, payload []byte) (*forge.WebhookEvent, error) {
	var e struct {
		Actor       *bbUser        `json:"actor"`
		Repository  *bbRepository  `json:"repository"`
		PullRequest *bbPullRequest `json:"pullrequest"`
		Comment     *bbComment     `json:"comment"`
		Push        struct {
			Changes []bbHookChange `json:"changes"`
		} `json:"push"`
	}
	if err := json.Unmarshal(payload, &e); err != nil {
		return nil, fmt.Errorf("bitbucket: decoding webhook payload: %w", err)
	}

	event := &forge.WebhookEvent{
		Type:       eventKey,
		DeliveryID: deliveryID,
		Payload:    json.RawMessage(payload),
	}
	if mapped, ok := bitbucketDeliveryEvents[eventKey]; ok {
		event.Type = mapped.typ
		event.Action = mapped.action
	}
	if e.Repository != nil && e.Repository.FullName != "" {
		repo := convertBitbucketRepo(*e.Repository)
		event.Repository = &repo
	}
	if e.Actor != nil {
		sender := convertBitbucketUser(*e.Actor)
		event.Sender = &sender
	}

	switch event.Type {
	case "push":
		if len(e.Push.Changes) > 0 {
			event.Push = convertBitbucketPushChange(e.Push.Changes[0])
		}
	case "pull_request", "pull_request_review":
		if e.PullRequest != nil {
			pr := convertBitbucketPR(*e.PullRequest)
			event.PullRequest = &pr
		}
	case "issue_comment":
		if e.PullRequest != nil {
			pr := convertBitbucketPR(*e.PullRequest)
			event.PullRequest = &pr
		}
		if e.Comment != nil {
			comment := convertBitbucketComment(*e.Comment)
			event.Comment = &comment
		}
	case "commit_comment":
		if e.Comment != nil {
			comment := convertBitbucketComment(*e.Comment)
			event.Comment = &comment
		}
	}

	return event, nil
}

// convertBitbucketPushChange converts one ref update from a push delivery.
// Bitbucket reports a deleted ref with no new state and a created ref with
// no old state.
func convertBitbucketPushChange(c bbHookChange) *forge.WebhookPush {
	push := &forge.WebhookPush{
		Before:  zeroSHA,
		After:   zeroSHA,
		Created: c.Created || c.Old == nil,
		Deleted: c.Closed || c.New == nil,
	}

	if c.Old != nil {
		push.Before = c.Old.Target.Hash
	}
	if c.New != nil {
		push.After = c.New.Target.Hash
	}
	ref := c.New
	if ref == nil {
		ref = c.Old
	}
	if ref != nil {
		push.Ref = bitbucketFullRef(ref.Type, ref.Name)
	}

	for _, commit := range c.Commits {
		name, email := splitBitbucketAuthor(commit.Author.Raw)
		wc := forge.WebhookCommit{
			SHA:         commit.Hash,
			Message:     commit.Message,
			URL:         commit.Links.HTML.Href,
			AuthorName:  name,
			AuthorEmail: email,
		}
		if t, err := time.Parse(time.RFC3339, commit.Date); err == nil {
			wc.Timestamp = t
		}
		push.Commits = append(push.Commits, wc)
	}
	return push
}

// bitbucketFullRef turns a ref type and short name from a push delivery into
// the full ref name the other forges send.
func bitbucketFullRef(refType, name string) string {
	switch refType {
	case "tag", "annotated_tag":
		return "refs/tags/" + name
	default:
		return "refs/heads/" + name
	}
}

// splitBitbucketAuthor splits a raw "Name <email>" commit author.
func splitBitbucketAuthor(raw string) (name, email string) {
	i := strings.LastIndex(raw, "<")
	if i < 0 || !strings.HasSuffix(raw, ">") {
		return strings.TrimSpace(raw), ""
	}
	return strings.TrimSpace(raw[:i]), raw[i+1 : len(raw)-1]
}
