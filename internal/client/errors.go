package client

import (
	"fmt"
	"strings"

	"github.com/nicolasacchi/clicore/cierrors"
)

// ValidationError is a single element of GitHub's REST `errors` array.
type ValidationError struct {
	Message  string `json:"message"`
	Type     string `json:"type"`
	Field    string `json:"field"`
	Resource string `json:"resource"`
	Code     string `json:"code"`
}

// APIError represents an error from the GitHub API.
//
// It doubles as the transport-independent error type for client-side guards
// (e.g. the write-safety confirm gate), which set Kind/Detail/Hint and leave
// StatusCode zero. Kind lets callers and agents dispatch on the failure class
// rather than parsing the message — "write_locked" means refused, not failed.
type APIError struct {
	StatusCode int
	Message    string
	Errors     []ValidationError

	// GraphQLType is the errors[].type (or extensions.code) of a GraphQL
	// failure; GraphQL returns HTTP 200, so this drives the exit code.
	GraphQLType string

	// Kind classifies non-transport errors raised before/around a request.
	// Empty for ordinary GitHub API failures. Currently: "write_locked" (6),
	// "validation" (3, client-side checks), "forbidden" (2, a status the
	// endpoint uses to mean missing permission) and "rate_limited" (5, a 403
	// that is GitHub's rate-limit answer).
	Kind   string
	Detail string // human-readable reason (used when StatusCode == 0)
	Hint   string // actionable next step, appended to Error()

	// AfterUnclear is set when an earlier attempt of the same request ended in
	// a 5xx or network error, so the server may already have processed it.
	AfterUnclear bool `json:"-"`
}

func (e *APIError) Error() string {
	// Client-side guard errors (no HTTP status) render from Detail/Hint.
	if e.Kind != "" && e.StatusCode == 0 {
		msg := e.Detail
		if msg == "" {
			msg = e.Kind
		}
		if e.Hint != "" {
			return fmt.Sprintf("%s — %s", msg, e.Hint)
		}
		return msg
	}
	if e.Message != "" {
		// 422 validation failures carry the actionable detail in Errors[], not Message
		// (which is just "Validation Failed"). Surface the first field-level reason so the
		// caller can see *what* failed — e.g. a missing required issue type.
		if e.StatusCode == 422 && len(e.Errors) > 0 {
			if detail := validationDetail(e.Errors[0]); detail != "" {
				return fmt.Sprintf("github: %d — %s (%s)", e.StatusCode, e.Message, detail)
			}
		}
		return fmt.Sprintf("github: %d — %s", e.StatusCode, e.Message)
	}
	if len(e.Errors) > 0 {
		return fmt.Sprintf("github: %d — %s", e.StatusCode, e.Errors[0].Message)
	}
	return fmt.Sprintf("github: %d", e.StatusCode)
}

// validationDetail renders the actionable part of a GitHub REST validation error element.
func validationDetail(v ValidationError) string {
	if v.Message != "" {
		return v.Message
	}
	var parts []string
	if v.Field != "" {
		parts = append(parts, v.Field)
	}
	if v.Code != "" {
		parts = append(parts, v.Code)
	}
	return strings.Join(parts, ": ")
}

// ExitCode returns the process exit code.
// ExitCode delegates to the shared table (auth=2, validation=3,
// not_found=4, rate_limited=5, write_locked=6, async_timeout=7, else 1).
//
// GitHub-specific refinements: REST 413 is a validation failure (3; 400, 409 and 422
// already map to 3 in the shared table),
// GraphQL errors (HTTP 200) are mapped from their error type, and the local
// kinds "validation" (3), "forbidden" (2) and "rate_limited" (5) win over the
// status.
func (e *APIError) ExitCode() int {
	switch e.Kind {
	case "validation":
		// Client-side validation (e.g. an attachment of an unsupported type or
		// over GitHub's size limit), refused before anything is sent.
		return 3
	case "forbidden":
		// A status that GitHub uses to mean "no permission" on a given
		// endpoint (the attachment upload answers 404 without write access).
		return 2
	case "rate_limited":
		// A 403 carrying Retry-After or X-RateLimit-Remaining: 0.
		return 5
	}
	if e.Kind == "" {
		switch e.StatusCode {
		case 413:
			return 3
		case 200:
			if code := graphQLExitCode(e.GraphQLType); code != 0 {
				return code
			}
		}
	}
	return cierrors.ExitCodeFor(e.StatusCode, e.Kind)
}

func graphQLExitCode(t string) int {
	switch strings.ToUpper(t) {
	case "NOT_FOUND":
		return 4
	case "FORBIDDEN", "UNAUTHORIZED", "INSUFFICIENT_SCOPES":
		return 2
	case "RATE_LIMITED", "RATE_LIMIT":
		return 5
	case "UNPROCESSABLE", "INVALID", "VALIDATION", "BAD_REQUEST", "BAD_USER_INPUT",
		"UNDEFINEDFIELD", "VARIABLEMISMATCH", "ARGUMENTLITERALSINCOMPATIBLE", "MISSINGREQUIREDARGUMENTS":
		return 3
	}
	return 0
}
