package attach

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// file creates name in dir with size bytes (sparse beyond the first byte, so
// oversize fixtures cost no disk).
func file(t *testing.T, dir, name string, size int64) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if _, err := f.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	return p
}

func TestInspect(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := func(name, target string) string {
		p := filepath.Join(dir, name)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	linkToKey := link("chart-link.png", file(t, dir, "id_rsa", 100))
	linkToVideo := link("video-link.png", file(t, dir, "clip.mp4", 100))
	linkToJPEG := link("photo-link.png", file(t, dir, "photo.jpg", 100))
	realDir, err := filepath.EvalSymlinks(dir) // the message names the resolved target
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		path     string
		wantMIME string
		wantKind Kind
		wantErr  string
	}{
		{"png", file(t, dir, "chart.png", 100), "image/png", Image, ""},
		{"upper-case extension", file(t, dir, "PHOTO.JPG", 100), "image/jpeg", Image, ""},
		{"svg", file(t, dir, "d.svg", 100), "image/svg+xml", Image, ""},
		{"pdf", file(t, dir, "report.pdf", 100), "application/pdf", File, ""},
		{"csv", file(t, dir, "data.csv", 100), "text/csv", File, ""},
		{"mov video", file(t, dir, "clip.mov", 100), "video/quicktime", Video, ""},
		{"image at the 10 MB limit", file(t, dir, "max.png", MaxImageBytes), "image/png", Image, ""},
		{"video over 10 MB is left to GitHub", file(t, dir, "big.mp4", 50<<20), "video/mp4", Video, ""},
		{"unknown type", file(t, dir, "chart.webp", 100), "", 0, "unsupported attachment type .webp"},
		{"executable", file(t, dir, "tool.exe", 100), "", 0, "unsupported attachment type .exe"},
		{"no extension", file(t, dir, "README", 100), "", 0, "unsupported attachment type (no extension)"},
		{"image over 10 MB", file(t, dir, "huge.png", MaxImageBytes+1), "", 0, "GitHub accepts images up to 10.0 MB"},
		{"file over 25 MB", file(t, dir, "huge.zip", MaxFileBytes+1), "", 0, "GitHub accepts files up to 25.0 MB"},
		{"video over 100 MB", file(t, dir, "huge.webm", MaxVideoBytes+1), "", 0, "GitHub accepts videos up to 100.0 MB"},
		{"empty", file(t, dir, "empty.png", 0), "", 0, "is empty"},
		{"missing", filepath.Join(dir, "nope.png"), "", 0, "no such file"},
		{"directory", filepath.Join(dir, "sub.png"), "", 0, "is a directory"},
		{"symlink named .png to a key file", linkToKey, "", 0, "is a symlink to " + filepath.Join(realDir, "id_rsa") + ", which is not a supported image"},
		{"symlink named .png to a video", linkToVideo, "", 0, "which is not a supported image"},
		{"symlink to another image type uses the target's MIME", linkToJPEG, "image/jpeg", Image, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Inspect(tc.path)
			if tc.wantErr != "" {
				var ae *Error
				if !errors.As(err, &ae) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want *Error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if a.MIME != tc.wantMIME || a.Kind != tc.wantKind {
				t.Fatalf("got %s/%s want %s/%s", a.MIME, a.Kind, tc.wantMIME, tc.wantKind)
			}
			if !filepath.IsAbs(a.Abs) || a.Name != filepath.Base(tc.path) || a.Path != tc.path {
				t.Fatalf("bad identity: %+v", a)
			}
		})
	}
}

func TestInspectAllDropsRepeats(t *testing.T) {
	dir := t.TempDir()
	p := file(t, dir, "chart.png", 10)
	q := file(t, dir, "notes.txt", 10)
	got, err := InspectAll([]string{p, q, filepath.Join(dir, ".", "chart.png")})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "chart.png" || got[1].Name != "notes.txt" {
		t.Fatalf("want chart.png, notes.txt once each, got %+v", got)
	}
}

func TestMarkdown(t *testing.T) {
	const u = "https://github.com/user-attachments/assets/abc"
	cases := []struct {
		asset Asset
		want  string
	}{
		{Asset{Name: "orders-by-week.png", Kind: Image}, "![orders-by-week](" + u + ")"},
		{Asset{Name: "v1.2.chart.jpeg", Kind: Image}, "![v1.2.chart](" + u + ")"},
		{Asset{Name: "a](evil).png", Kind: Image}, `![a\](evil)](` + u + ")"},
		{Asset{Name: "report.pdf", Kind: File}, "[report.pdf](" + u + ")"},
		{Asset{Name: "demo.mp4", Kind: Video}, u},
	}
	for _, tc := range cases {
		if got := tc.asset.Markdown(u); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.asset.Name, got, tc.want)
		}
	}
}

func TestAppendBlock(t *testing.T) {
	lines := []string{"![a](u1)", "[b.pdf](u2)"}
	cases := []struct{ body, want string }{
		{"", "![a](u1)\n\n[b.pdf](u2)"},
		{"  \n", "![a](u1)\n\n[b.pdf](u2)"},
		{"Weekly orders", "Weekly orders\n\n![a](u1)\n\n[b.pdf](u2)"},
		{"Weekly orders\n\n\n", "Weekly orders\n\n![a](u1)\n\n[b.pdf](u2)"},
	}
	for _, tc := range cases {
		if got := AppendBlock(tc.body, lines); got != tc.want {
			t.Errorf("AppendBlock(%q) = %q want %q", tc.body, got, tc.want)
		}
	}
	if got := AppendBlock("x", nil); got != "x" {
		t.Errorf("no lines must leave the body alone, got %q", got)
	}
}

func TestFindAndRewriteLocalImages(t *testing.T) {
	dir := t.TempDir()
	file(t, dir, "chart.png", 10)
	file(t, dir, "my chart.png", 10)
	file(t, dir, "clip.mp4", 10)
	if err := os.Mkdir(filepath.Join(dir, "img"), 0o755); err != nil {
		t.Fatal(err)
	}
	file(t, filepath.Join(dir, "img"), "b.png", 10)
	abs := func(n string) string { return filepath.Join(dir, n) }
	urls := map[string]string{
		abs("chart.png"):    "U1",
		abs("my chart.png"): "U2",
		abs("clip.mp4"):     "U3",
		abs("img/b.png"):    "U4",
	}
	kinds := map[string]Kind{abs("clip.mp4"): Video}

	cases := []struct {
		name        string
		body        string
		wantRefs    int
		wantSkipped int
		want        string
	}{
		{"relative path", "see ![c](chart.png) here", 1, 0, "see ![c](U1) here"},
		{"same file twice, two spellings", "![a](chart.png)\n![b](./chart.png)", 2, 0, "![a](U1)\n![b](U1)"},
		{"title kept", `![c](chart.png "Orders")`, 1, 0, `![c](U1 "Orders")`},
		{"subdirectory", "![b](img/b.png)", 1, 0, "![b](U4)"},
		{"absolute path", "![c](" + abs("chart.png") + ")", 1, 0, "![c](U1)"},
		{"angle brackets with a space", "![c](<my chart.png>)", 1, 0, "![c](U2)"},
		{"percent-encoded space", "![c](my%20chart.png)", 1, 0, "![c](U2)"},
		{"https URL untouched", "![l](https://example.com/chart.png)", 0, 0, "![l](https://example.com/chart.png)"},
		{"http URL untouched", "![l](http://example.com/chart.png)", 0, 0, "![l](http://example.com/chart.png)"},
		{"protocol-relative untouched", "![l](//example.com/chart.png)", 0, 0, "![l](//example.com/chart.png)"},
		{"data URI untouched", "![l](data:image/png;base64,AAAA)", 0, 0, "![l](data:image/png;base64,AAAA)"},
		{"existing asset URL untouched", "![l](https://github.com/user-attachments/assets/x)", 0, 0, "![l](https://github.com/user-attachments/assets/x)"},
		{"plain link is not an image", "[c](chart.png)", 0, 0, "[c](chart.png)"},
		{"escaped bang", `\![c](chart.png)`, 0, 0, `\![c](chart.png)`},
		{"inline code", "`![c](chart.png)`", 0, 0, "`![c](chart.png)`"},
		{"fenced code", "```md\n![c](chart.png)\n```\n![d](chart.png)", 1, 0, "```md\n![c](chart.png)\n```\n![d](U1)"},
		{"tilde fence", "~~~\n![c](chart.png)\n~~~", 0, 0, "~~~\n![c](chart.png)\n~~~"},
		{"missing file reported", "![c](nope.png)", 0, 1, "![c](nope.png)"},
		{"directory reported", "![c](img)", 0, 1, "![c](img)"},
		{"video becomes a bare URL", "![](clip.mp4)", 1, 0, "U3"},
		{"nested brackets in alt", "![a [b] c](chart.png)", 1, 0, "![a [b] c](U1)"},
		{"fence inside a blockquote", "> ```\n> ![q](chart.png)\n> ```\n![d](chart.png)", 1, 0, "> ```\n> ![q](chart.png)\n> ```\n![d](U1)"},
		{"fence indented in a list item", "1. item\n\n    ```\n    ![x](chart.png)\n    ```\n- ![y](chart.png)", 1, 0,
			"1. item\n\n    ```\n    ![x](chart.png)\n    ```\n- ![y](U1)"},
		{"fence opened on a list marker line", "- ```md\n  ![x](chart.png)\n  ```", 0, 0, "- ```md\n  ![x](chart.png)\n  ```"},
		{"longer outer fence holds a shorter one", "````\n```\n![a](chart.png)\n```\n````\n![z](chart.png)", 1, 0,
			"````\n```\n![a](chart.png)\n```\n````\n![z](U1)"},
		{"HTML comment on one line", "<!-- ![h](chart.png) --> ![v](chart.png)", 1, 0, "<!-- ![h](chart.png) --> ![v](U1)"},
		{"HTML comment over several lines", "<!--\n![h](chart.png)\n-->\n![v](chart.png)", 1, 0, "<!--\n![h](chart.png)\n-->\n![v](U1)"},
		{"comment opener in inline code is not a comment", "`<!--` ![v](chart.png)", 1, 0, "`<!--` ![v](U1)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			refs, skipped := FindLocalImages(tc.body, dir)
			if len(refs) != tc.wantRefs || len(skipped) != tc.wantSkipped {
				t.Fatalf("refs=%d skipped=%d, want %d/%d (%+v %+v)", len(refs), len(skipped), tc.wantRefs, tc.wantSkipped, refs, skipped)
			}
			if got := Rewrite(tc.body, refs, urls, kinds); got != tc.want {
				t.Fatalf("Rewrite = %q want %q", got, tc.want)
			}
		})
	}
}
