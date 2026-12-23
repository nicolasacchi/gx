package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/a/b":                     "https://example.com/a/b",
		"https://example.com/@team/x":                 "https://example.com/@team/x",
		"https://user:pw@example.com/x":               "https://***@example.com/x",
		"HTTPS://token@example.com":                   "HTTPS://***@example.com",
		"https://u:p@w@example.com/x":                 "https://***@example.com/x",
		"https://u:p/w?a#b@example.com/x":             "https://***", // does not parse: the "@" may be in the fragment
		"https://user:p w@example.com/x":              "https://***@example.com/x",
		"https://example.com/x?key=S1&b=S2":           "https://example.com/x?key=***&b=***",
		"https://example.com/x?S1":                    "https://example.com/x?***",
		"https://example.com/x?key=S1=S2;k=S3#to=S4":  "https://example.com/x?key=***&k=***#***",
		"https://example.com?u=https://a:b@c.example": "https://example.com?u=***",
		"https://example.com/x#S1?S2":                 "https://example.com/x#***",
		"https:/user:pw@example.com/x":                "https:/***@example.com/x",    // one slash: read as a file name
		"https:user:pw@example.com/x?k=S1":            "https:***@example.com/x?***", // no slash
		"https:pw@example.com":                        "https:***@example.com",
		"https//user:pw@example.com/x":                "https//***@example.com/x",
		"htps:user:pw@example.com/x":                  "htps:***@example.com/x",
		"user:pw@example.com/x?k=S1":                  "***@example.com/x?***", // no scheme
		"//user:p/w@example.com/x":                    "***@example.com/x",
		"notes/10:30 a@b.md":                          "notes/10:30 a@b.md",
		"team@example.md":                             "team@example.md",
		"ftp://user:pw@example.com/x":                 "ftp://***@example.com/x",
		"plan?v=1#a@b.md":                             "plan?v=1#a@b.md",
		"/tmp/a b.md":                                 "/tmp/a b.md",
	} {
		if got := redactURL(in); got != want {
			t.Errorf("redactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every form holds S3CRET where a well-formed URL has its credentials, its
// query or its fragment.
func TestRedactMistypedURLs(t *testing.T) {
	for in, want := range map[string]string{
		// bad scheme
		"htps:example.com/x?sig=S3CRET":         "htps:example.com/x?***",
		"htps:/example.com/x?sig=S3CRET":        "htps:/example.com/x?***",
		"htps//example.com/x?sig=S3CRET":        "htps//example.com/x?***",
		"hrtps//example.com/x?sig=S3CRET":       "hrtps//example.com/x?***",
		"https;//u:S3CRET@example.com/x":        "https;//***@example.com/x",
		"https.//example.com/x#t=S3CRET":        "https.//example.com/x#***",
		"://u:S3CRET@example.com/x":             "://***@example.com/x",
		":S3CRET@example.com/x":                 "***@example.com/x",
		"https://https://u:S3CRET@example.com/": "https://***@example.com/",
		// slashes
		"https:example.com/x?sig=S3CRET":      "https:example.com/x?***",
		"https:/example.com/x?a=b@c&S3CRET":   "https:/***",
		`https:\\example.com\x?sig=S3CRET`:    `https:\\example.com\x?***`,
		"//example.com/x?S3CRET":              "//example.com/x?***",
		"https:/ /u:S3CRET@example.com/x?k=1": "https:/***@example.com/x?***",
		// no scheme
		"example.com/x?sig=S3CRET":      "example.com/x?***",
		"example.com/x?S3CRET":          "example.com/x?***",
		"example.com?sig=S3CRET":        "example.com?***",
		"example.com/x#token=S3CRET":    "example.com/x#***",
		"localhost:3000/x?sig=S3CRET":   "localhost:3000/x?***",
		"S3CRET@example.com/x":          "***@example.com/x",
		"//S3CRET@example.com/x?k=1":    "***@example.com/x?***",
		"example.com:443/x?sig=S3CRET ": "example.com:443/x?***",
		"localhost:3000/x?S3CRET":       "localhost:3000/x?***",
		"localhost:3000/x#S3CRET":       "localhost:3000/x#***",
		"localhost/x?sig=S3CRET":        "localhost/x?***",
		"[::1]:80/x?sig=S3CRET":         "[::1]:80/x?***",
		"münchen.example/x?sig=S3CRET":  "münchen.example/x?***",
		`example.com\x?sig=S3CRET`:      `example.com\x?***`,
		// colon or slashes replaced
		"https;example.com/x?sig=S3CRET":   "https;example.com/x?***",
		"https=//example.com/x?sig=S3CRET": "https=//example.com/x?***",
		"https/example.com/x?sig=S3CRET":   "https/example.com/x?***",
		"https example.com/x?sig=S3CRET":   "https example.com/x?***",
		"ttps:example.com/x?S3CRET":        "ttps:example.com/x?***",
		// spaces and what a copy brings along
		"https ://u:S3CRET@example.com/x":        "https ://***@example.com/x",
		"https: //example.com/x?sig=S3CRET":      "https: //example.com/x?***",
		"https://exa mple.com/x?sig=S3CRET":      "https://exa mple.com/x?***",
		"https://example.com/x ?sig=S3CRET":      "https://example.com/x ?sig=***",
		"u:S3\nCRET@example.com/x":               "***@example.com/x",
		`"https://example.com/x?sig=S3CRET"`:     `"https://example.com/x?***`,
		"<https://u:S3CRET@example.com/x>":       "<https://***@example.com/x>",
		"see https://u:S3CRET@example.com/x":     "see https://***@example.com/x",
		"url=https://example.com/x?sig=S3CRET":   "url=https://example.com/x?***",
		"\ufeffhttps://example.com/x?sig=S3CRET": "\ufeffhttps://example.com/x?***",
		// escapes
		"https://example.com/%zz?sig=S3CRET":                 "https://example.com/%zz?***",
		"https://example.com/%zz#S3CRET":                     "https://example.com/%zz#***",
		"https://example.com/x%3Fsig=S3CRET":                 "https://example.com/x?***",
		"https://example.com/x%3Fsig%3DS3CRET":               "https://example.com/x?***",
		"https%3A%2F%2Fu%3AS3CRET%40example.com%2Fx%3Fk%3D1": "https%3A%2F%2F***%40example.com%2Fx?***",
		"https%3A%2F%2Fexample.com%2Fx%3Fsig%3DS3CRET":       "https%3A%2F%2Fexample.com%2Fx?***",
		"https%253A%252F%252Fexample.com%252Fx%253Fs=S3CRET": "https%253A%252F%252Fexample.com%252Fx?***",
		"https://u:S3CRET%40example.com/x":                   "https://***%40example.com/x",
		// user name and password
		"https://u:S3CRET":                             "https://***",
		"https://u:1S3CRET/x":                          "https://***",
		"https://u:12/S3CRET@example.com/x":            "https://***@example.com/x",
		"https://S3/CRET@example.com/x":                "https://***@example.com/x",
		"https://u:S3?CRET@example.com/x":              "https://***",
		"https://example.com/https://u:S3CRET@a.b/x":   "https://***@a.b/x",
		"https://example.com/x?https://u:S3CRET@a.b=1": "https://example.com/x?***",
		// query without "?", and a token with padding
		"https://example.com/x&sig=S3CRET":        "https://example.com/x?***",
		"https://example.com/x;jsession=S3CRET/y": "https://example.com/x?***",
		"https://example.com/x?S3CRET==":          "https://example.com/x?***",
	} {
		got := redactURL(in)
		if got != want {
			t.Errorf("redactURL(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "CRET") {
			t.Errorf("redactURL(%q) = %q shows the secret", in, got)
		}
	}
}

// Without a scheme a fragment is hidden when a host name comes first, unless it
// ends in a file extension.
func TestRedactBareSecretWithoutScheme(t *testing.T) {
	for in, want := range map[string]string{
		"example.com/x#S3CRET":                      "example.com/x#***",
		"example.com/#S3CRET":                       "example.com/#***",
		"example.com/x #S3CRET":                     "example.com/x #***",
		"example.com/app#/reset/S3CRET":             "example.com/app#***",
		"example.com/x#eyJhbGciOi.eyJzdWIi.S3CRETx": "example.com/x#***",
		"a.b.example.com/x.html#S3CRET":             "a.b.example.com/x.html#***",
		"example.com:443/x#S3CRET":                  "example.com:443/x#***",
		"example.com:443#S3CRET":                    "example.com:443#***",
		"example.com:443?S3CRET":                    "example.com:443?***",
		"192.0.2.1/x#S3CRET":                        "192.0.2.1/x#***",
		"localhost/x#S3CRET":                        "localhost/x#***",
		"localhost/x?S3CRET":                        "localhost/x?***",
		"münchen.example/x#S3CRET":                  "münchen.example/x#***",
		"münchen.example/x?S3CRET":                  "münchen.example/x?***",
		`example.com\x#S3CRET`:                      `example.com\x#***`,
		"example.com/x%23S3CRET":                    "example.com/x#***",
		"example.com/x%3FS3CRET":                    "example.com/x?***",
		"https/example.com/x#S3CRET":                "https/example.com/x#***",
		"https example.com/x#S3CRET":                "https example.com/x#***",
		"htps//example.com/x#S3CRET":                "htps//example.com/x#***",
		`"example.com/x#S3CRET"`:                    `"example.com/x#***`,
		" <example.com/x#S3CRET>":                   " <example.com/x#***",
	} {
		if got := redactURL(in); got != want {
			t.Errorf("redactURL(%q) = %q, want %q", in, got, want)
		}
	}
	for _, s := range []string{
		"report #3.png", "notes.v2/x#1.html", "a.b/c#d", "./img/x#final.png", "../site.old/x#1", "/srv/example.com/x#1", "img/x#final",
		"Screenshot 2026-01-01 at 09-13-42 issue #123 details.png", "README.md#setup", "page.html#top", "main.go#L10",
		"my.project/issue #12.md", "example.com/x#final.png", "site.old/x#1.markdown", "conf.d/x#1", "1.2.3/notes#4", "owner/repo.js#12",
		"example.com/100%.md", "example.com/what%3F.md", "first.last@example.com", "C# notes", "issue #12", "example.com/x",
	} {
		if got := redactURL(s); got != s {
			t.Errorf("redactURL(%q) = %q, want it unchanged", s, got)
		}
	}
}

func TestRedactURLKeepsOtherText(t *testing.T) {
	for _, s := range []string{
		"", "123", "#123", "12a", "-", "plan.md", "notes/plan #2.md", "notes/what?.md", "report.v2?draft.md", "README.md#setup",
		"docs//a#1.md", "R&D/a;b.md", "a=b.md", "C:/docs/plan.md", "/tmp/100%23.md", "team@example.com", "note: 10:30, a & b?",
		"https.md", "http/notes?.md", "https://example.com/a&b/c;d", "https://example.com/what%3F/x", "https://example.com:8443/@team/x",
		"https://[::1]:8080/x", "http://localhost:3000/x",
	} {
		if got := redactURL(s); got != s {
			t.Errorf("redactURL(%q) = %q, want it unchanged", s, got)
		}
	}
}

func TestHideURL(t *testing.T) {
	link := "https://u:SECRET@example.com/x"
	orig := &client.APIError{StatusCode: 422, Message: "bad " + link,
		Errors: []client.ValidationError{{Message: link + " refused"}}}
	want := "github: 422 — bad https://***@example.com/x (https://***@example.com/x refused)"
	if got := hideURL(orig, link); got.Error() != want || exitCodeOf(got) != 3 {
		t.Errorf("got %q (exit %d), want %q", got, exitCodeOf(got), want)
	}
	if other := errors.New("eof"); hideURL(other, link) != other {
		t.Error("an error that is not GitHub's must be returned as it is")
	}
}
