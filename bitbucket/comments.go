package bitbucket

import (
	"time"

	forge "github.com/git-pkgs/forge"
)

type bbComment struct {
	ID      int `json:"id"`
	Content struct {
		Raw string `json:"raw"`
	} `json:"content"`
	User  *bbUser `json:"user"`
	Links struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
	CreatedOn string `json:"created_on"`
	UpdatedOn string `json:"updated_on"`
}

type bbCommentsResponse struct {
	Values []bbComment `json:"values"`
	Next   string      `json:"next"`
}

func convertBitbucketComment(bb bbComment) forge.Comment {
	result := forge.Comment{
		ID:      int64(bb.ID),
		Body:    bb.Content.Raw,
		HTMLURL: bb.Links.HTML.Href,
	}
	if bb.User != nil {
		result.Author = convertBitbucketUser(*bb.User)
	}
	if t, err := time.Parse(time.RFC3339, bb.CreatedOn); err == nil {
		result.CreatedAt = t
	}
	if t, err := time.Parse(time.RFC3339, bb.UpdatedOn); err == nil {
		result.UpdatedAt = t
	}
	return result
}
