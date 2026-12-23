package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// uploadsURL is the host of GitHub's user-attachments endpoint. A var (not a
// const) so tests can point it at an httptest server (OverrideUploadsEndpoint).
var uploadsURL = "https://uploads.github.com"

// UploadsEndpoint returns the attachment upload URL (without query string).
func UploadsEndpoint() string {
	return strings.TrimRight(uploadsURL, "/") + "/user-attachments/assets"
}

// RepositoryID returns the numeric id of the configured repository
// (GET /repos/{owner}/{repo} → .id), which the attachment endpoint needs. The
// result is cached on the client. A 404 means the repository does not exist
// or the token cannot see it.
func (c *Client) RepositoryID(ctx context.Context) (int64, error) {
	if c.repoID > 0 {
		return c.repoID, nil
	}
	data, err := c.GetAbsolute(ctx, fmt.Sprintf("%s/repos/%s/%s", baseURL, c.owner, c.repo))
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 404 {
			apiErr.Message = fmt.Sprintf("repository %s/%s not found (or not visible to this token)", c.owner, c.repo)
		}
		return 0, err
	}
	var repo struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &repo); err != nil || repo.ID <= 0 {
		return 0, fmt.Errorf("repository %s/%s: response has no numeric id", c.owner, c.repo)
	}
	c.repoID = repo.ID
	return repo.ID, nil
}

// UploadAttachment uploads one file through GitHub's user-attachments
// endpoint and returns the asset URL (https://github.com/user-attachments/assets/<uuid>).
//
// The endpoint is UNDOCUMENTED (it is what the web uploader and `gh --attach`
// use) and may change. It is a non-idempotent POST: like every write it is
// refused under --dry-run, retried only on rate limits (the request was
// rejected, not processed) and never on network errors or 5xx, so a retry
// cannot create a duplicate asset.
//
// The asset keeps the repository's visibility (404 without auth on a private
// repository) and lives only while a body references its URL; an unreferenced
// upload is an orphan.
func (c *Client) UploadAttachment(ctx context.Context, repoID int64, name, contentType string, data []byte) (string, error) {
	q := url.Values{}
	q.Set("name", name)
	q.Set("content_type", contentType)
	q.Set("repository_id", strconv.FormatInt(repoID, 10))
	target := UploadsEndpoint() + "?" + q.Encode()

	resp, err := c.do(ctx, request{
		method:      "POST",
		url:         target,
		body:        data,
		write:       true,
		raw:         true,
		contentType: contentType,
		dryRunNote: fmt.Sprintf("upload %s (%d bytes, %s) to %s/%s (repository id %d) via POST %s",
			name, len(data), contentType, c.owner, c.repo, repoID, UploadsEndpoint()),
	})
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			explainUploadError(apiErr, name, c.owner+"/"+c.repo)
		}
		return "", err
	}
	var asset struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(resp, &asset) != nil || asset.URL == "" {
		return "", fmt.Errorf("upload of %s returned no asset URL (the undocumented endpoint may have changed): %s", name, truncate(string(resp), 200))
	}
	if u, err := url.Parse(asset.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("upload of %s returned an invalid asset URL %q", name, asset.URL)
	}
	return asset.URL, nil
}

// explainUploadError rewrites the message of a failed upload so it names the
// file and the likely cause, and sets Kind where the status alone would map to
// the wrong exit code.
func explainUploadError(e *APIError, name, repo string) {
	detail := e.Message
	if e.StatusCode == 422 && len(e.Errors) > 0 {
		if d := validationDetail(e.Errors[0]); d != "" {
			detail = fmt.Sprintf("%s (%s)", detail, d)
		}
	}
	if e.Kind == "rate_limited" {
		// A 403 that is a rate limit, not a permission problem.
		e.Message = fmt.Sprintf("upload of %s rate limited after retries: %s", name, detail)
		e.Errors = nil
		return
	}
	switch e.StatusCode {
	case 401:
		e.Message = fmt.Sprintf("upload of %s: bad credentials (%s)", name, detail)
	case 403:
		e.Message = fmt.Sprintf("upload of %s refused: the token cannot attach files to %s (%s)", name, repo, detail)
	case 404:
		// The endpoint answers 404, not 403, when the token cannot write to the
		// repository (the repository itself was just resolved), so this is a
		// permission problem: exit 2, not 4.
		e.Kind = "forbidden"
		e.Message = fmt.Sprintf("upload of %s refused with 404: attaching files needs write (push) access to %s; "+
			"if the token has it, the undocumented upload endpoint may have changed", name, repo)
	case 413, 422:
		e.Message = fmt.Sprintf("GitHub rejected %s: %s", name, detail)
	case 429:
		e.Message = fmt.Sprintf("upload of %s rate limited after retries: %s", name, detail)
	default:
		e.Message = fmt.Sprintf("upload of %s failed: %s", name, detail)
	}
	e.Errors = nil // folded into Message above
}
