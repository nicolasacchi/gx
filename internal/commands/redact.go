package commands

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/nicolasacchi/gx/internal/client"
)

const hidden = "***"

var (
	// urlStart matches the start of a URL, mistyped or not, with the text before
	// it: a scheme with one slash or more (also percent-encoded or backslashes),
	// http(s) also with its colon or slashes missing or misplaced.
	urlStart = regexp.MustCompile(`^[^:/?#@&=%\\]*(?:\s*:/+|\s*:?\\\\+|%(?:25)*3[Aa](?:%(?:25)*2[Ff])+)|` +
		`^[^\w/]*(?i:h[htps]*)\s*(?:[:;.,]?\s*//|:)`)
	// schemeSep is a scheme's end anywhere in a text.
	schemeSep = regexp.MustCompile(`:/|:\\\\|%(?:25)*3[Aa]%(?:25)*2[Ff]`)
	// bareURL lists the forms of a URL typed without scheme.
	bareURL = []*regexp.Regexp{
		regexp.MustCompile(`^\s*//`),
		regexp.MustCompile(`(?s)^\s*[^/\s:@]*:.*@`), // user:password@
		// token@host/, which an e-mail address is not
		regexp.MustCompile(`^\s*(?:\w*[;.,]?//)?[^/\s@?#]+@[\w-]+(?:\.[\w-]+)+(?::\d+)?[/?#]`),
		// host.name/path?query
		regexp.MustCompile(`^\s*(?:\w*[;.,]?//)?[\w-]+(?:\.[\w-]+)+(?::\d+)?/[^?#]*\?`),
		// scheme:host.name/path?query and host:port/path?query, also with a "#"
		regexp.MustCompile(`^\s*(?:\w+[:;=,][\w-]+(?:\.[\w-]+)+(?::\d+)?|[\w-]+:\d+)(?:/[^?#]*)?[?#]`),
		// host.name, then name=value without a "?" before
		regexp.MustCompile(`^\s*(?:\w*[;.,]?//)?[\w-]+(?:\.[\w-]+)+(?::\d+)?(?:/[^?#]*)?[&;][^=]*=`),
		// name=value in a query or fragment, after a host or a path of any form
		regexp.MustCompile(`^[^?#]*[./:\\][^?#]*[?#][^\s=?#]+=`),
	}
	// hostTail matches a query or fragment, captured, after a host name in front
	// of a "/" or with a port. A host name has a dot and ends in letters, or is
	// an IPv4 address or localhost.
	hostTail = regexp.MustCompile(`(?s)^[^\pL\d./\\]*(?i:h[htps]*[\s/]+|\w*[;.,]?//)?` +
		`(?:(?:[\pL\d_-]+\.)+\pL{2,}|\d+(?:\.\d+){3}|localhost)(?::\d+|(?::\d+)?[/\\][^?#]*?)` +
		`(?:[?#]|%(?:25)*(?:3[Ff]|23))(.+)$`)
	// fileExt ends a file name, such as "site.old/draft #2.md".
	fileExt = regexp.MustCompile(`\.(?:\pL[\pL\d]{0,4}|markdown)$`)
	// encodedAt is the end of a user name and password, also percent-encoded.
	encodedAt = regexp.MustCompile(`@|%(?:25)*40`)
	// badPort is an authority whose ":" does not start a port: user:password.
	badPort = regexp.MustCompile(`^[^/\\?#%]*(?::|%(?:25)*3[Aa])[^\d/\\?#%]|^[^/\\?#%]*(?::|%(?:25)*3[Aa])\d+[^\d/\\?#%]`)
	// tailStart is where a query or fragment starts, also percent-encoded or
	// with its "?" missing; plainTail leaves out the encoded marks without a
	// value after them, which a well-formed path may hold.
	tailStart = regexp.MustCompile(`[?#]|%(?:25)*(?:3[Ff]|23)|[&;][^/&;=?#]*=`)
	plainTail = regexp.MustCompile(`[?#]|%(?:25)*(?:3[Ff]|23)[^/?#]*(?:=|%(?:25)*3[Dd])|[&;][^/&;=?#]*=`)
	// paramName is a query parameter's name that can be shown.
	paramName = regexp.MustCompile(`^[\w.\-\[\]]+$`)
)

// redactURL returns s fit for a message: without user name and password, with
// the names but not the values of the query, and without the fragment. It fails
// closed: of a URL that does not parse the names go too, and all of it when its
// user name and password cannot be told from the rest. Text that does not look
// like a URL, mistyped or not, is returned unchanged.
func redactURL(s string) string {
	start := urlStart.FindString(s)
	if start == "" && !looksLikeBareURL(s) {
		return s
	}
	rest := s[len(start):]
	if parsesAsURL(s) {
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			rest = hideUserInfo(rest[:i]) + rest[i:]
		} else {
			rest = hideUserInfo(rest)
		}
		return start + hideTail(rest)
	}
	// Where the host ends is unknown (a password may hold a "/" or a "?").
	if at := encodedAt.FindAllStringIndex(rest, -1); at != nil {
		last := at[len(at)-1]
		if tailStart.MatchString(rest[:last[0]]) {
			return start + hidden // the "@" may be the password's end or in the query
		}
		rest = hidden + rest[last[0]:]
	} else if start != "" && badPort.MatchString(rest) {
		return start + hidden
	}
	if i := tailStart.FindStringIndex(rest); i != nil {
		mark := "?"
		if m := rest[i[0]:i[1]]; m == "#" || strings.HasSuffix(m, "23") {
			mark = "#"
		}
		rest = rest[:i[0]] + mark + hidden
	}
	return start + rest
}

func looksLikeBareURL(s string) bool {
	if schemeSep.MatchString(s) {
		return true
	}
	for _, re := range bareURL {
		if re.MatchString(s) {
			return true
		}
	}
	m := hostTail.FindStringSubmatch(s)
	return m != nil && !fileExt.MatchString(m[1])
}

// parsesAsURL reports whether s is a URL whose host is certain. An "@" after a
// host without a dot is not: in https://user:12/34@example.com the host is the
// user name. Neither is one after a second scheme.
func parsesAsURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	path := u.EscapedPath()
	if !encodedAt.MatchString(path + "?" + u.RawQuery + "#" + u.EscapedFragment()) {
		return true
	}
	return strings.Contains(u.Hostname(), ".") && !schemeSep.MatchString(path)
}

func hideUserInfo(authority string) string {
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		return hidden + authority[i:]
	}
	return authority
}

// hideTail hides the values of the query, and the fragment, of a URL that
// parses.
func hideTail(rest string) string {
	i := plainTail.FindStringIndex(rest)
	if i == nil {
		return rest
	}
	base, tail := rest[:i[0]], rest[i[0]:]
	if tail[0] != '?' && tail[0] != '#' {
		return base + "?" + hidden
	}
	tail, _, hasFragment := strings.Cut(tail, "#")
	if query := strings.TrimPrefix(tail, "?"); query != "" {
		params := strings.FieldsFunc(query, func(r rune) bool { return r == '&' || r == ';' })
		for i, p := range params {
			// A parameter without a value may itself be a token, "=" its padding.
			name, value, _ := strings.Cut(p, "=")
			if strings.Trim(value, "=") != "" && paramName.MatchString(name) {
				params[i] = name + "=" + hidden
			} else {
				params[i] = hidden
			}
		}
		base += "?" + strings.Join(params, "&")
	}
	if hasFragment {
		base += "#" + hidden
	}
	return base
}

// hideURL redacts link in a GitHub error that quotes it back.
func hideURL(err error, link string) error {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	shown := redactURL(link)
	clean := *apiErr
	clean.Message = strings.ReplaceAll(clean.Message, link, shown)
	clean.Errors = append([]client.ValidationError(nil), clean.Errors...)
	for i := range clean.Errors {
		clean.Errors[i].Message = strings.ReplaceAll(clean.Errors[i].Message, link, shown)
	}
	return &clean
}
