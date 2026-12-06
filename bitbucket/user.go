package bitbucket

import (
	"context"
	"strings"

	forge "github.com/git-pkgs/forge"
)

// bbUser is a Bitbucket account: a user, team or app user. Bitbucket stopped
// returning username for users in 2019 and recommends nickname in its place.
type bbUser struct {
	Username    string `json:"username"`
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
	UUID        string `json:"uuid"`
	Links       struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
		Avatar struct {
			Href string `json:"href"`
		} `json:"avatar"`
	} `json:"links"`
}

// convertBitbucketUser uses the username as the login where Bitbucket still
// returns one and the nickname otherwise.
func convertBitbucketUser(bb bbUser) forge.User {
	login := bb.Username
	if login == "" {
		login = bb.Nickname
	}
	return forge.User{
		Login:     login,
		Name:      bb.DisplayName,
		AvatarURL: bb.Links.Avatar.Href,
		HTMLURL:   bb.Links.HTML.Href,
	}
}

// accountRef identifies an account named by the caller in a request body. A
// UUID in braces, the form Bitbucket uses for account UUIDs, is sent as uuid
// and anything else as a username, which Bitbucket deprecated for users.
func accountRef(name string) map[string]string {
	if strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}") {
		return map[string]string{"uuid": name}
	}
	return map[string]string{"username": name}
}

func (f *bitbucketForge) GetAuthenticatedUser(ctx context.Context) (*forge.User, error) {
	rs := &bitbucketRepoService{token: f.token, httpClient: f.httpClient}
	var bb bbUser
	if err := rs.getJSON(ctx, bitbucketAPI+"/user", &bb); err != nil {
		return nil, err
	}

	// Bitbucket only returns email addresses from the separate /user/emails
	// endpoint, so Email is left empty.
	user := convertBitbucketUser(bb)
	return &user, nil
}
