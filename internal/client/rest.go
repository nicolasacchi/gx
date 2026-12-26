package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// baseURL is a var (not const) so tests can point it at an httptest server.
var baseURL = "https://api.github.com"

const (
	timeout       = 30 * time.Second
	uploadTimeout = 10 * time.Minute
	maxRetries    = 3
	maxBackoff    = 60 * time.Second
)

// Client talks to both GitHub REST and GraphQL APIs.
type Client struct {
	http       *http.Client
	uploadHTTP *http.Client // long timeout: attachment bodies can be 100 MB
	token      string
	owner      string
	repo       string
	verbose    bool
	dryRun     bool
	repoID     int64 // cached numeric repository id (RepositoryID)
}

// New creates a GitHub API client.
func New(token, owner, repo string, verbose bool) *Client {
	return &Client{
		http:       &http.Client{Timeout: timeout, CheckRedirect: keepMethod},
		uploadHTTP: &http.Client{Timeout: uploadTimeout, CheckRedirect: keepMethod},
		token:      token,
		owner:      owner,
		repo:       repo,
		verbose:    verbose,
	}
}

// keepMethod stops at a redirect that would turn a write into a GET, as
// net/http does on a 301, 302 or 303. GitHub answers 301 for an issue that was
// transferred: following it would read the issue in its new repository, get a
// 200 and report a change that was never made. A 307 or 308 (renamed
// repository) keeps the method and the body and is followed.
func keepMethod(req *http.Request, via []*http.Request) error {
	if req.Method != via[0].Method {
		return http.ErrUseLastResponse
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// DryRun reports whether the client refuses state-changing requests.
func (c *Client) DryRun() bool { return c.dryRun }

// SetDryRun makes the client refuse every state-changing request: instead of
// sending it, the client prints the intended mutation to stderr and returns
// ErrDryRun. Reads (GET and GraphQL queries) are unaffected.
func (c *Client) SetDryRun(on bool) { c.dryRun = on }

// Owner returns the configured org/user.
func (c *Client) Owner() string { return c.owner }

// Repo returns the configured repository name.
func (c *Client) Repo() string { return c.repo }

func (c *Client) setHeaders(req *http.Request, r request) {
	req.Header.Set("Authorization", "Bearer "+c.token)
	if r.raw {
		// Attachment upload: the verified recipe sends no API version header.
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", r.contentType)
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
}

// request is one HTTP call through send's chokepoint.
type request struct {
	method string
	url    string
	body   []byte
	// readOnlyPost marks a POST that only reads (GraphQL queries) so it may be
	// retried like a GET; write marks a state-changing request, which
	// --dry-run never sends.
	readOnlyPost bool
	write        bool
	// raw marks a binary attachment upload: body is the file's bytes, sent
	// with contentType on the long-timeout client and never echoed.
	raw         bool
	contentType string
	// dryRunNote, when set, replaces the default "would METHOD URL + body"
	// notice (used for uploads, whose body is binary).
	dryRunNote string
	// header, when set, receives the headers of a successful answer.
	header *http.Header
}

func (c *Client) repoPath(path string) string {
	return fmt.Sprintf("%s/repos/%s/%s/%s", baseURL, c.owner, c.repo, strings.TrimLeft(path, "/"))
}

// doRequest sends a REST request. Every non-GET method here is a write.
func (c *Client) doRequest(ctx context.Context, method, rawURL string, body any) (json.RawMessage, error) {
	return c.send(ctx, method, rawURL, body, false, method != http.MethodGet && method != http.MethodHead)
}

// send marshals a JSON body and passes the request to do, the single
// chokepoint for every HTTP request. readOnlyPost marks a POST that only reads
// (GraphQL queries) so it may be retried like a GET; write marks a
// state-changing request, which --dry-run never sends.
func (c *Client) send(ctx context.Context, method, rawURL string, body any, readOnlyPost, write bool) (json.RawMessage, error) {
	// Marshal the body once so it can be re-buffered on each retry attempt
	// (an io.Reader is consumed by the first send).
	var bodyBytes []byte
	if body != nil {
		if raw, ok := body.(json.RawMessage); ok {
			bodyBytes = raw
		} else {
			b, err := json.Marshal(body)
			if err != nil {
				return nil, fmt.Errorf("marshal body: %w", err)
			}
			bodyBytes = b
		}
	}
	return c.do(ctx, request{method: method, url: rawURL, body: bodyBytes, readOnlyPost: readOnlyPost, write: write})
}

// do is the single chokepoint for every HTTP request: the dry-run guard, the
// retry policy and the verbose log all live here.
func (c *Client) do(ctx context.Context, r request) (json.RawMessage, error) {
	method, rawURL, bodyBytes := r.method, r.url, r.body

	if r.write && c.dryRun {
		if r.dryRunNote != "" {
			fmt.Fprintf(os.Stderr, "--dry-run: would %s\n", r.dryRunNote)
			return nil, ErrDryRun
		}
		return nil, c.dryRunStop(method, rawURL, bodyBytes)
	}

	httpClient := c.http
	if r.raw {
		httpClient = c.uploadHTTP
	}
	safeToRetry := idempotent(method) || r.readOnlyPost

	var lastErr error
	unclear := false // an earlier attempt may have been processed
	for attempt := 0; attempt <= maxRetries; attempt++ {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}

		req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
		if err != nil {
			return nil, err
		}
		c.setHeaders(req, r)

		if c.verbose {
			fmt.Fprintf(os.Stderr, "→ %s %s\n", method, rawURL)
			if r.raw {
				// Never log the token: the Authorization value is redacted.
				fmt.Fprintf(os.Stderr, "  Authorization: Bearer %s, Accept: %s, Content-Type: %s, body: %d bytes\n",
					redactedMarker, req.Header.Get("Accept"), req.Header.Get("Content-Type"), len(bodyBytes))
			}
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			// Transient network error (conn reset/refused, EOF). Retried only when
			// the request is idempotent or a read-only POST; otherwise it may have
			// reached the server and committed state.
			if attempt < maxRetries && safeToRetry {
				lastErr = err
				unclear = true
				delay := capDelay(time.Duration(1<<attempt) * time.Second)
				if c.verbose {
					fmt.Fprintf(os.Stderr, "  ↻ retrying after %s (network error, attempt %d/%d): %s\n", delay, attempt+1, maxRetries, err)
				}
				select {
				case <-time.After(delay):
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return nil, err
		}
		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read response: %w", readErr)
		}

		if c.verbose {
			fmt.Fprintf(os.Stderr, "← %d (%d bytes)\n", resp.StatusCode, len(respBody))
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, &APIError{
				StatusCode: resp.StatusCode,
				Kind:       "validation",
				Message: fmt.Sprintf("this request changed nothing: the resource has moved to %s (a transferred issue has a new repository and number)",
					resp.Header.Get("Location")),
			}
		}
		if resp.StatusCode >= 400 {
			apiErr := &APIError{StatusCode: resp.StatusCode, AfterUnclear: unclear}
			_ = json.Unmarshal(respBody, apiErr) // best effort: a non-JSON body is kept as the message below
			if apiErr.Message == "" {
				apiErr.Message = string(respBody)
			}
			// Retry rate limits (any method, the request was rejected not processed)
			// and transient 5xx (skip POST to avoid duplicate creates).
			if attempt < maxRetries && isRetryable(resp, safeToRetry) {
				delay := retryDelay(resp, attempt)
				if c.verbose {
					fmt.Fprintf(os.Stderr, "  ↻ retrying after %s (status %d, attempt %d/%d)\n", delay, resp.StatusCode, attempt+1, maxRetries)
				}
				lastErr = apiErr
				unclear = unclear || resp.StatusCode >= 500
				select {
				case <-time.After(delay):
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			if rateLimited403(resp) {
				// GitHub signals primary/secondary rate limits with a 403 too;
				// it is a rate limit (exit 5), not an auth failure (exit 2).
				apiErr.Kind = "rate_limited"
			}
			return nil, apiErr
		}

		if r.header != nil {
			*r.header = resp.Header
		}
		if resp.StatusCode == 204 || len(respBody) == 0 {
			return json.RawMessage("null"), nil
		}
		return json.RawMessage(respBody), nil
	}
	return nil, lastErr
}

// isRetryable reports whether a failed response should be retried. Rate limits
// (429, or 403 carrying a Retry-After) are always safe to retry because the
// request was rejected before processing. Transient 5xx are retried only for
// idempotent methods and read-only POSTs, since a gateway 5xx can follow a
// committed write (duplicate creates).
// A bare 403 without Retry-After (auth failure or a secondary limit that has no
// hint) is NOT retried — hammering a secondary limit only extends the block.
func isRetryable(resp *http.Response, safeToRetry bool) bool {
	switch {
	case resp.StatusCode == 429:
		return true
	case resp.StatusCode == 403:
		return resp.Header.Get("Retry-After") != ""
	case resp.StatusCode >= 500:
		return safeToRetry
	default:
		return false
	}
}

// rateLimited403 reports whether a 403 is GitHub's rate-limit answer (a
// Retry-After, or X-RateLimit-Remaining: 0) rather than missing permission.
func rateLimited403(resp *http.Response) bool {
	return resp.StatusCode == 403 &&
		(resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0")
}

// retryDelay computes how long to wait before the next attempt, honoring
// Retry-After (seconds) then X-RateLimit-Reset (epoch), falling back to
// exponential backoff (1s, 2s, 4s …). Always clamped to [1s, maxBackoff].
func retryDelay(resp *http.Response, attempt int) time.Duration {
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs >= 0 {
			return capDelay(time.Duration(secs) * time.Second)
		}
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset := resp.Header.Get("X-RateLimit-Reset"); reset != "" {
			if epoch, err := strconv.ParseInt(reset, 10, 64); err == nil {
				if d := time.Until(time.Unix(epoch, 0)); d > 0 {
					return capDelay(d)
				}
			}
		}
	}
	return capDelay(time.Duration(1<<attempt) * time.Second)
}

func capDelay(d time.Duration) time.Duration {
	switch {
	case d > maxBackoff:
		return maxBackoff
	case d < time.Second:
		return time.Second
	default:
		return d
	}
}

// GetAbsolute performs a GET request on an absolute URL (not repo-scoped).
func (c *Client) GetAbsolute(ctx context.Context, absoluteURL string) (json.RawMessage, error) {
	return c.doRequest(ctx, "GET", absoluteURL, nil)
}

// GetRoot performs a REST GET request on a path outside the repository, such
// as search/issues.
func (c *Client) GetRoot(ctx context.Context, path string, params url.Values) (json.RawMessage, error) {
	return c.doRequest(ctx, "GET", baseURL+"/"+path+"?"+params.Encode(), nil)
}

// Get performs a REST GET request on a repo-scoped path.
func (c *Client) Get(ctx context.Context, path string, params url.Values) (json.RawMessage, error) {
	u := c.repoPath(path)
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	return c.doRequest(ctx, "GET", u, nil)
}

var nextLink = regexp.MustCompile(`<([^>]*)>;\s*rel="next"`)

// GetPage is Get for one page of a list. next holds the parameters of the page
// that follows, nil on the last one. They come from the Link header, because a
// long list (issues past 10,000 rows) refuses page numbers and wants the cursor
// that GitHub puts there.
func (c *Client) GetPage(ctx context.Context, path string, params url.Values) (data json.RawMessage, next url.Values, err error) {
	var header http.Header
	data, err = c.do(ctx, request{method: http.MethodGet, url: c.repoPath(path) + "?" + params.Encode(), header: &header})
	if err != nil {
		return nil, nil, err
	}
	if m := nextLink.FindStringSubmatch(header.Get("Link")); m != nil {
		u, err := url.Parse(m[1])
		if err != nil {
			return nil, nil, fmt.Errorf("next page of %s: %w", path, err)
		}
		next = u.Query()
	}
	return data, next, nil
}

// Post performs a REST POST request on a repo-scoped path.
func (c *Client) Post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.doRequest(ctx, "POST", c.repoPath(path), body)
}

// Patch performs a REST PATCH request on a repo-scoped path.
func (c *Client) Patch(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.doRequest(ctx, "PATCH", c.repoPath(path), body)
}

// Put performs a REST PUT request on a repo-scoped path.
func (c *Client) Put(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.doRequest(ctx, "PUT", c.repoPath(path), body)
}

// Delete performs a REST DELETE request on a repo-scoped path.
func (c *Client) Delete(ctx context.Context, path string) error {
	_, err := c.doRequest(ctx, "DELETE", c.repoPath(path), nil)
	return err
}

// DeleteBody performs a REST DELETE request with a JSON body (e.g. removing
// assignees, which GitHub models as DELETE .../assignees with an assignees array).
func (c *Client) DeleteBody(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.doRequest(ctx, "DELETE", c.repoPath(path), body)
}

// idempotent reports whether a method may be replayed after a transport error
// or a 5xx without risking a duplicated side effect.
func idempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	}
	return false
}

// ErrDryRun is returned in place of sending a state-changing request when the
// client is in dry-run mode. The intended mutation has already been printed;
// the CLI entry point treats it as success (exit 0).
var ErrDryRun = errors.New("dry-run: mutation not sent")

// redactedMarker stands in for the token in verbose output.
const redactedMarker = "***REDACTED***"

func (c *Client) dryRunStop(method, target string, body []byte) error {
	fmt.Fprintf(os.Stderr, "--dry-run: would %s %s\n", method, target)
	if len(body) > 0 {
		fmt.Fprintf(os.Stderr, "  body: %s\n", body)
	}
	fmt.Fprintln(os.Stderr, "note: only the first write is shown; the command may send more")
	return ErrDryRun
}

// WriteNoted performs a state-changing REST request on a repo-scoped path like
// Post, Patch and Delete, but under --dry-run it prints note (one line about
// the content) instead of the JSON body, for requests that carry a whole
// document.
func (c *Client) WriteNoted(ctx context.Context, method, path string, body any, note string) (json.RawMessage, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal body: %w", err)
		}
		payload = b
	}
	u := c.repoPath(path)
	return c.do(ctx, request{
		method:     method,
		url:        u,
		body:       payload,
		write:      true,
		dryRunNote: fmt.Sprintf("%s %s\n  %s", method, u, note),
	})
}
