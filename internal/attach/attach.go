// Package attach validates local files for GitHub's attachment upload API
// (images and videos only) and renders the Markdown that references an
// uploaded asset. It does no network I/O: the upload itself is
// client.UploadAttachment.
package attach

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Kind decides the size limit and how an asset is referenced in Markdown.
type Kind int

const (
	// Image renders inline: ![name](url).
	Image Kind = iota
	// Video renders as a player when its bare URL is a paragraph of its own.
	Video
)

func (k Kind) String() string {
	if k == Video {
		return "video"
	}
	return "image"
}

// Size limits from GitHub's "Attaching files" help page
// (docs.github.com/en/get-started/writing-on-github/working-with-advanced-formatting/attaching-files):
// 10 MB for images and GIFs, 10 MB (free plan) or 100 MB (paid plan) for
// videos. The plan is unknown client-side, so videos use the 100 MB bound and
// GitHub refuses the rest (exit 3). MB is taken as MiB, matching gh.
const (
	MaxImageBytes int64 = 10 << 20
	MaxVideoBytes int64 = 100 << 20
)

// Limit returns the largest accepted size for a kind.
func (k Kind) Limit() int64 {
	if k == Video {
		return MaxVideoBytes
	}
	return MaxImageBytes
}

type fileType struct {
	mime string
	kind Kind
}

// types are the files the upload API accepts: images and videos, by
// extension, as on GitHub's "Attaching files" help page. .webp is deliberately
// absent: it is not on the documented list.
var types = map[string]fileType{
	".png":  {"image/png", Image},
	".gif":  {"image/gif", Image},
	".jpg":  {"image/jpeg", Image},
	".jpeg": {"image/jpeg", Image},
	".svg":  {"image/svg+xml", Image},
	".bmp":  {"image/bmp", Image},
	".tif":  {"image/tiff", Image},
	".tiff": {"image/tiff", Image},
	".mp4":  {"video/mp4", Video},
	".mov":  {"video/quicktime", Video},
	".webm": {"video/webm", Video},
}

// webOnly are the other types on GitHub's "Attaching files" list (documents,
// text and data, code, archives, audio). The web UI attaches them through a
// browser-session flow (github.com/user-attachments/files/...); the upload API
// gx uses refuses them. Verified live on 17 Dec 2026: csv, tsv, txt, md, json,
// pdf, zip, gz, xlsx, docx and pptx all answered 422 "content_type is not
// included in the list of allowed content types", and a csv was refused even
// sent as application/octet-stream or text/plain. gx refuses them before any
// request, with a message that points to the web UI, or to gx artifacts for
// the Markdown and HTML documents in artifactDocs.
var webOnly = map[string]bool{
	".pdf": true, ".docx": true, ".pptx": true, ".xlsx": true, ".xls": true, ".xlsm": true,
	".odt": true, ".fodt": true, ".ods": true, ".fods": true, ".odp": true, ".fodp": true,
	".odg": true, ".fodg": true, ".odf": true, ".rtf": true, ".doc": true, ".txt": true, ".md": true,
	".copilotmd": true, ".csv": true, ".tsv": true, ".log": true, ".json": true, ".jsonc": true,
	".c": true, ".cs": true, ".cpp": true, ".css": true, ".drawio": true, ".dmp": true, ".html": true,
	".htm": true, ".java": true, ".js": true, ".ipynb": true, ".patch": true, ".php": true,
	".cpuprofile": true, ".pdb": true, ".py": true, ".sh": true, ".sql": true, ".ts": true,
	".tsx": true, ".xml": true, ".yaml": true, ".yml": true, ".zip": true, ".gz": true, ".tgz": true,
	".debug": true, ".msg": true, ".eml": true, ".mp3": true, ".wav": true,
}

// artifactDocs are the webOnly types that can be attached to an issue from the
// command line another way: as an issue artifact (gx artifacts create).
var artifactDocs = map[string]bool{".md": true, ".html": true, ".htm": true}

// SupportedExtensions lists the accepted (image and video) extensions, sorted,
// without dots.
func SupportedExtensions() []string {
	out := make([]string, 0, len(types))
	for ext := range types {
		out = append(out, strings.TrimPrefix(ext, "."))
	}
	sort.Strings(out)
	return out
}

// Error is a client-side validation failure: nothing was sent.
type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

func invalid(format string, a ...any) error { return &Error{msg: fmt.Sprintf(format, a...)} }

// Asset is one validated local file.
type Asset struct {
	Path string // as the caller wrote it
	Abs  string // absolute, cleaned: the identity used to upload a file once
	Name string // base name, sent as the upload's name
	Size int64
	MIME string
	Kind Kind
}

// Inspect validates a local file against the types the upload API accepts
// (images and videos) and their size limits. Errors are *Error (client-side
// validation).
func Inspect(path string) (Asset, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Asset{}, invalid("%s: %v", path, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Asset{}, invalid("%s: no such file", path)
		}
		return Asset{}, invalid("%s: %v", path, err)
	}
	if fi.IsDir() {
		return Asset{}, invalid("%s is a directory", path)
	}
	if !fi.Mode().IsRegular() {
		return Asset{}, invalid("%s is not a regular file", path)
	}
	if fi.Size() == 0 {
		return Asset{}, invalid("%s is empty", path)
	}
	ext := strings.ToLower(filepath.Ext(abs))
	t, ok := types[ext]
	if !ok && artifactDocs[ext] {
		return Asset{}, invalid("%s: GitHub's upload API accepts only images and videos (%s); attach a %s document to an issue with `gx artifacts create <issue> %s`",
			path, strings.Join(SupportedExtensions(), ", "), ext, path)
	}
	if !ok && webOnly[ext] {
		return Asset{}, invalid("%s: GitHub's upload API accepts only images and videos (%s); attach a %s file in the GitHub web UI instead (drag it into the comment box), or paste short text into the body",
			path, strings.Join(SupportedExtensions(), ", "), ext)
	}
	if !ok {
		shown := ext
		if shown == "" {
			shown = "(no extension)"
		}
		return Asset{}, invalid("%s: unsupported attachment type %s (GitHub accepts: %s)", path, shown, strings.Join(SupportedExtensions(), ", "))
	}
	if limit := t.kind.Limit(); fi.Size() > limit {
		return Asset{}, invalid("%s is %s; GitHub accepts %ss up to %s", path, humanSize(fi.Size()), t.kind, humanSize(limit))
	}
	// The name decides the type, but a symlink's bytes are its target's: a
	// chart.png planted as a link to ~/.ssh/id_rsa (e.g. in a cloned
	// repository whose Markdown --upload-local-images is scanning) would
	// otherwise be uploaded as an image. The target must be of the same kind.
	if real, err := filepath.EvalSymlinks(abs); err == nil && filepath.Base(real) != filepath.Base(abs) {
		rt, ok := types[strings.ToLower(filepath.Ext(real))]
		if !ok || rt.kind != t.kind {
			return Asset{}, invalid("%s is a symlink to %s, which is not a supported %s; refusing to upload it", path, real, t.kind)
		}
		t = rt
	}
	return Asset{Path: path, Abs: abs, Name: filepath.Base(abs), Size: fi.Size(), MIME: t.mime, Kind: t.kind}, nil
}

// InspectAll validates paths and drops repeats of the same file (by absolute
// path), keeping the first occurrence's order.
func InspectAll(paths []string) ([]Asset, error) {
	seen := map[string]bool{}
	var out []Asset
	for _, p := range paths {
		a, err := Inspect(p)
		if err != nil {
			return nil, err
		}
		if seen[a.Abs] {
			continue
		}
		seen[a.Abs] = true
		out = append(out, a)
	}
	return out, nil
}

// Markdown renders the reference GitHub's web uploader would insert:
// ![name without extension](url) for an image and the bare URL for a video (a
// paragraph holding only the URL renders as a player).
func (a Asset) Markdown(assetURL string) string {
	if a.Kind == Video {
		return assetURL
	}
	return fmt.Sprintf("![%s](%s)", escapeLabel(strings.TrimSuffix(a.Name, filepath.Ext(a.Name))), assetURL)
}

// labelEscaper keeps a file name from breaking out of [...]: a name holding
// "](x)" would otherwise close the label and point the link elsewhere.
var labelEscaper = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, "\n", " ", "\r", " ")

func escapeLabel(s string) string { return labelEscaper.Replace(s) }

// AppendBlock appends one Markdown line per asset to body, each its own
// paragraph (a video needs that to render as a player).
func AppendBlock(body string, lines []string) string {
	if len(lines) == 0 {
		return body
	}
	block := strings.Join(lines, "\n\n")
	if strings.TrimSpace(body) == "" {
		return block
	}
	return strings.TrimRight(body, " \t\r\n") + "\n\n" + block
}

func humanSize(n int64) string {
	const mib = 1 << 20
	if n >= mib {
		return fmt.Sprintf("%.1f MB", float64(n)/mib)
	}
	if n >= 1<<10 {
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
