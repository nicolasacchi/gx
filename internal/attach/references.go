package attach

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Ref is one inline Markdown image reference, ![alt](target "title"), whose
// target is a local file.
type Ref struct {
	Start, End             int // the whole reference, body[Start:End]
	TargetStart, TargetEnd int // the target, including <> when written so
	Target                 string
	Abs                    string // resolved absolute path of the target
}

// Skipped is an image reference that looked local but was left unchanged.
type Skipped struct {
	Target string
	Reason string
}

// schemeRe matches a URL scheme (http:, https:, data:, mailto:, …).
var schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*:`)

// FindLocalImages returns the inline image references in body whose target is
// a local path naming an existing regular file. Relative targets resolve
// against baseDir. URLs (any scheme, or //host), fragments and references in
// fenced code blocks (also inside blockquotes and list items), inline code
// spans and HTML comments are ignored. Targets that look local but do not name
// a file are returned as skipped, so the caller can warn. Reference-style
// images ([alt][id]) and HTML <img> tags are not rewritten. Indented (4-space)
// code blocks are not detected: references in them are treated as live.
func FindLocalImages(body, baseDir string) ([]Ref, []Skipped) {
	var refs []Ref
	var skipped []Skipped
	for _, r := range scanImages(body) {
		t := r.Target
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") || schemeRe.MatchString(t) {
			continue
		}
		abs, ok := resolveLocal(t, baseDir)
		if !ok {
			skipped = append(skipped, Skipped{Target: t, Reason: "no such file"})
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil || !fi.Mode().IsRegular() {
			skipped = append(skipped, Skipped{Target: t, Reason: "not a regular file"})
			continue
		}
		r.Abs = abs
		refs = append(refs, r)
	}
	return refs, skipped
}

// resolveLocal maps a target to an absolute path that exists: the target as
// written, then percent-decoded (a Markdown link writes a space as %20).
func resolveLocal(target, baseDir string) (string, bool) {
	cands := []string{unescapeMarkdown(target)}
	if dec, err := url.PathUnescape(cands[0]); err == nil && dec != cands[0] {
		cands = append(cands, dec)
	}
	for _, c := range cands {
		p := c
		if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		p = filepath.Clean(p)
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// unescapeMarkdown drops the backslash of a Markdown escape (\( \) \  …).
func unescapeMarkdown(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && isPunct(s[i+1]) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isPunct(c byte) bool { return strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~ ", c) >= 0 }

// Rewrite replaces each reference's target with the uploaded URL for its file
// (urls is keyed by Ref.Abs). A video reference is replaced whole by its bare
// URL, which GitHub renders as a player when it stands alone in a paragraph.
// References without a URL are left unchanged.
func Rewrite(body string, refs []Ref, urls map[string]string, kinds map[string]Kind) string {
	sorted := append([]Ref(nil), refs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start > sorted[j].Start })
	for _, r := range sorted {
		u, ok := urls[r.Abs]
		if !ok {
			continue
		}
		if kinds[r.Abs] == Video {
			body = body[:r.Start] + u + body[r.End:]
			continue
		}
		body = body[:r.TargetStart] + u + body[r.TargetEnd:]
	}
	return body
}

// scanImages finds every inline image reference outside code and outside
// HTML comments.
func scanImages(body string) []Ref {
	var refs []Ref
	inFence, inComment := false, false
	var fenceChar byte
	fenceLen := 0
	offset := 0
	for _, line := range strings.SplitAfter(body, "\n") {
		start := offset
		offset += len(line)
		if !inComment {
			if ch, n, ok := fenceOpen(line); ok {
				if !inFence {
					inFence, fenceChar, fenceLen = true, ch, n
					continue
				}
				if ch == fenceChar && n >= fenceLen && strings.TrimSpace(strings.TrimLeft(fenceText(line), string(ch))) == "" {
					inFence = false
					continue
				}
			}
		}
		if inFence {
			continue
		}
		var found []Ref
		found, inComment = scanLine(line, start, inComment)
		refs = append(refs, found...)
	}
	return refs
}

// listMarkerRe matches a list item marker (-, *, +, 1. or 1)) and the space
// after it.
var listMarkerRe = regexp.MustCompile(`^(?:[-*+]|[0-9]{1,9}[.)])[ \t]+`)

// fenceText strips what can stand in front of a fence inside a container:
// blockquote markers (> > …), list item markers and indentation, so a fence
// nested in a quote or a list item is still recognised. Erring towards "this
// is a fence" leaves references unrewritten rather than rewriting code.
func fenceText(line string) string {
	s := strings.TrimRight(line, "\r\n")
	for {
		s = strings.TrimLeft(s, " \t")
		switch {
		case strings.HasPrefix(s, ">"):
			s = s[1:]
		case listMarkerRe.MatchString(s):
			s = s[len(listMarkerRe.FindString(s)):]
		default:
			return s
		}
	}
}

// fenceOpen reports whether line is a code fence (``` or ~~~), possibly
// inside a blockquote or a list item, and returns its character and length.
func fenceOpen(line string) (byte, int, bool) {
	s := fenceText(line)
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return 0, 0, false
	}
	ch := s[0]
	n := 0
	for n < len(s) && s[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.Contains(s[n:], "`") {
		return 0, 0, false // a backtick fence's info string cannot hold a backtick
	}
	return ch, n, true
}

// scanLine finds image references in one line, skipping inline code spans and
// HTML comments. inComment says the line starts inside a comment opened on an
// earlier line; the result says whether the line ends inside one.
func scanLine(line string, base int, inComment bool) ([]Ref, bool) {
	var refs []Ref
	i := 0
	if inComment {
		end := strings.Index(line, "-->")
		if end < 0 {
			return nil, true
		}
		i = end + 3
	}
	for i < len(line) {
		c := line[i]
		switch {
		case c == '<' && strings.HasPrefix(line[i:], "<!--"):
			end := strings.Index(line[i+4:], "-->")
			if end < 0 {
				return refs, true
			}
			i += 4 + end + 3
		case c == '\\':
			i += 2
		case c == '`':
			n := run(line, i, '`')
			if end := closingTicks(line, i+n, n); end >= 0 {
				i = end + n
			} else {
				i += n
			}
		case c == '!' && i+1 < len(line) && line[i+1] == '[':
			if r, end, ok := parseImage(line, i); ok {
				r.Start += base
				r.End += base
				r.TargetStart += base
				r.TargetEnd += base
				refs = append(refs, r)
				i = end
			} else {
				i += 2
			}
		default:
			i++
		}
	}
	return refs, false
}

func run(s string, i int, ch byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == ch {
		n++
	}
	return n
}

// closingTicks returns the index of the next run of exactly n backticks.
func closingTicks(s string, from, n int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		m := run(s, i, '`')
		if m == n {
			return i
		}
		i += m
	}
	return -1
}

// parseImage parses ![alt](target "title") at line[i]. It returns the
// reference (offsets relative to line) and the index just past it.
func parseImage(line string, i int) (Ref, int, bool) {
	j := i + 2
	depth := 1
	for ; j < len(line) && depth > 0; j++ {
		switch line[j] {
		case '\\':
			j++
		case '[':
			depth++
		case ']':
			depth--
		}
	}
	if depth != 0 || j >= len(line) || line[j] != '(' {
		return Ref{}, 0, false
	}
	j++ // past '('
	j = skipSpace(line, j)
	if j >= len(line) {
		return Ref{}, 0, false
	}
	var ts, te int
	var target string
	if line[j] == '<' {
		k := j + 1
		for k < len(line) && line[k] != '>' && line[k] != '\n' {
			if line[k] == '\\' {
				k++
			}
			k++
		}
		if k >= len(line) || line[k] != '>' {
			return Ref{}, 0, false
		}
		ts, te, target = j, k+1, line[j+1:k]
		j = k + 1
	} else {
		k := j
		parens := 0
	loop:
		for k < len(line) {
			switch line[k] {
			case '\\':
				k += 2
				continue
			case '(':
				parens++
			case ')':
				if parens == 0 {
					break loop
				}
				parens--
			case ' ', '\t', '\n', '\r':
				break loop
			}
			k++
		}
		if k > len(line) {
			k = len(line)
		}
		ts, te, target = j, k, line[j:k]
		j = k
	}
	j = skipSpace(line, j)
	if j < len(line) && (line[j] == '"' || line[j] == '\'' || line[j] == '(') {
		closer := line[j]
		if closer == '(' {
			closer = ')'
		}
		k := j + 1
		for k < len(line) && line[k] != closer {
			if line[k] == '\\' {
				k++
			}
			k++
		}
		if k >= len(line) {
			return Ref{}, 0, false
		}
		j = skipSpace(line, k+1)
	}
	if j >= len(line) || line[j] != ')' {
		return Ref{}, 0, false
	}
	return Ref{Start: i, End: j + 1, TargetStart: ts, TargetEnd: te, Target: target}, j + 1, true
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}
