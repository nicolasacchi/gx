// Package attach validates local files for GitHub's attachment uploader and
// renders the Markdown that references an uploaded asset. It does no network
// I/O: the upload itself is client.UploadAttachment.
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
	// File is any other supported attachment: [name.ext](url).
	File
)

func (k Kind) String() string {
	switch k {
	case Image:
		return "image"
	case Video:
		return "video"
	}
	return "file"
}

// Size limits from GitHub's "Attaching files" help page
// (docs.github.com/en/get-started/writing-on-github/working-with-advanced-formatting/attaching-files):
// 10 MB for images and GIFs, 10 MB (free plan) or 100 MB (paid plan) for
// videos, 25 MB for all other files. The plan is unknown client-side, so
// videos use the 100 MB bound and GitHub refuses the rest (exit 3). MB is
// taken as MiB, matching gh.
const (
	MaxImageBytes int64 = 10 << 20
	MaxVideoBytes int64 = 100 << 20
	MaxFileBytes  int64 = 25 << 20
)

// Limit returns the largest accepted size for a kind.
func (k Kind) Limit() int64 {
	switch k {
	case Image:
		return MaxImageBytes
	case Video:
		return MaxVideoBytes
	}
	return MaxFileBytes
}

type fileType struct {
	mime string
	kind Kind
}

// types is GitHub's documented list of attachment types, by extension. Images
// and videos are supported in every context; the rest are documented for
// issue, pull request and discussion comments (the endpoint is the same).
// .webp is deliberately absent: it is not on the documented list.
var types = map[string]fileType{
	// Image and media files
	".png":  {"image/png", Image},
	".gif":  {"image/gif", Image},
	".jpg":  {"image/jpeg", Image},
	".jpeg": {"image/jpeg", Image},
	".svg":  {"image/svg+xml", Image},
	".mp4":  {"video/mp4", Video},
	".mov":  {"video/quicktime", Video},
	".webm": {"video/webm", Video},
	// Other images
	".bmp":  {"image/bmp", Image},
	".tif":  {"image/tiff", Image},
	".tiff": {"image/tiff", Image},
	// Documents
	".pdf":  {"application/pdf", File},
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", File},
	".pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", File},
	".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", File},
	".xls":  {"application/vnd.ms-excel", File},
	".xlsm": {"application/vnd.ms-excel.sheet.macroenabled.12", File},
	".odt":  {"application/vnd.oasis.opendocument.text", File},
	".fodt": {"application/vnd.oasis.opendocument.text-flat-xml", File},
	".ods":  {"application/vnd.oasis.opendocument.spreadsheet", File},
	".fods": {"application/vnd.oasis.opendocument.spreadsheet-flat-xml", File},
	".odp":  {"application/vnd.oasis.opendocument.presentation", File},
	".fodp": {"application/vnd.oasis.opendocument.presentation-flat-xml", File},
	".odg":  {"application/vnd.oasis.opendocument.graphics", File},
	".fodg": {"application/vnd.oasis.opendocument.graphics-flat-xml", File},
	".odf":  {"application/vnd.oasis.opendocument.formula", File},
	".rtf":  {"application/rtf", File},
	".doc":  {"application/msword", File},
	// Text and data
	".txt":       {"text/plain", File},
	".md":        {"text/markdown", File},
	".copilotmd": {"text/markdown", File},
	".csv":       {"text/csv", File},
	".tsv":       {"text/tab-separated-values", File},
	".log":       {"text/plain", File},
	".json":      {"application/json", File},
	".jsonc":     {"application/json", File},
	// Development and code
	".c":          {"text/x-c", File},
	".cs":         {"text/x-csharp", File},
	".cpp":        {"text/x-c++src", File},
	".css":        {"text/css", File},
	".drawio":     {"application/vnd.jgraph.mxfile", File},
	".dmp":        {"application/octet-stream", File},
	".html":       {"text/html", File},
	".htm":        {"text/html", File},
	".java":       {"text/x-java", File},
	".js":         {"text/javascript", File},
	".ipynb":      {"application/x-ipynb+json", File},
	".patch":      {"text/x-diff", File},
	".php":        {"application/x-httpd-php", File},
	".cpuprofile": {"application/json", File},
	".pdb":        {"application/octet-stream", File},
	".py":         {"text/x-python", File},
	".sh":         {"application/x-sh", File},
	".sql":        {"application/sql", File},
	".ts":         {"text/x-typescript", File},
	".tsx":        {"text/x-typescript", File},
	".xml":        {"application/xml", File},
	".yaml":       {"application/yaml", File},
	".yml":        {"application/yaml", File},
	// Archives
	".zip": {"application/zip", File},
	".gz":  {"application/gzip", File},
	".tgz": {"application/gzip", File},
	// Communication and logs
	".debug": {"text/plain", File},
	".msg":   {"application/vnd.ms-outlook", File},
	".eml":   {"message/rfc822", File},
	// Audio
	".mp3": {"audio/mpeg", File},
	".wav": {"audio/wav", File},
}

// SupportedExtensions lists the accepted extensions, sorted, without dots.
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

// Inspect validates a local file against GitHub's documented types and size
// limits. Errors are *Error (client-side validation).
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
// ![name without extension](url) for an image, the bare URL for a video (a
// paragraph holding only the URL renders as a player), and [name.ext](url)
// for any other file.
func (a Asset) Markdown(assetURL string) string {
	switch a.Kind {
	case Image:
		return fmt.Sprintf("![%s](%s)", escapeLabel(strings.TrimSuffix(a.Name, filepath.Ext(a.Name))), assetURL)
	case Video:
		return assetURL
	}
	return fmt.Sprintf("[%s](%s)", escapeLabel(a.Name), assetURL)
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
