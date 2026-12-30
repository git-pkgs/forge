package gitea

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"code.gitea.io/sdk/gitea"
)

// maxErrorResponseBytes caps the body read from an error response.
const maxErrorResponseBytes = 1 << 16

// send makes a request to the API path made up of segments, which are escaped,
// and fails unless the server answers with a 2xx status. A non-nil in is sent
// as JSON. It replaces SDK calls that report a refusal only as a false result,
// without the server's reason.
func (f *giteaForge) send(ctx context.Context, op, method string, in any, segments ...string) error {
	u := f.APIBaseURL()
	for _, s := range segments {
		// Dot segments get resolved, which would address another endpoint.
		if s == "" || s == "." || s == ".." {
			return fmt.Errorf("%s: invalid path segment %q", op, s)
		}
		u += "/" + url.PathEscape(s)
	}

	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if f.token != "" {
		req.Header.Set("Authorization", "token "+f.token)
	}

	hc := f.httpClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return checkResponse(op, resp)
}

// checkResponse returns an error with the server's message unless resp has a
// 2xx status.
func checkResponse(op string, resp *http.Response) error {
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return nil
	}
	var body struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxErrorResponseBytes)).Decode(&body)
	return wrapErr(op, &gitea.Response{Response: resp}, errors.New(body.Message))
}
