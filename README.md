# gx

CLI for [GitHub Projects](https://docs.github.com/en/issues/planning-and-tracking-with-projects) management. Handles sub-issues, iterations (sprints), milestones (epics), and project board field updates — everything `gh` CLI can't do. Designed for AI agent integration.

## Install

```bash
go install github.com/nicolasacchi/gx/cmd/gx@latest
```

Or build from source:

```bash
git clone https://github.com/nicolasacchi/gx.git
cd gx
make install
```

## Why gx?

The `gh` CLI handles basic issue CRUD but can't:

| Gap | gh | gx |
|-----|----|----|
| **Sub-issues** | No support | `gx sub-issues add/remove/list` |
| **Iterations (sprints)** | No commands | `gx iterations list/current` |
| **Milestones** | Only a flag on issue create | `gx milestones list/create/close/issues` |
| **Project field updates** | Requires manual ID lookups | `gx items set 123 --status "In Progress"` |
| **Overview** | Impossible | `gx overview` (parallel health snapshot) |

Use `gh` for code (PRs, CI, repos, releases, auth) and `gx` for tasks (issues + Projects v2).
Full comparison and decision guide: [`docs/gx-vs-gh.md`](docs/gx-vs-gh.md).

## Quick Start

```bash
# Auth: reuses gh CLI token automatically
gh auth login

# Or set explicitly
export GITHUB_TOKEN=ghp_...

# List issues
gx issues list --owner myorg --repo myrepo --label "type:bug"

# Sub-issues (the killer feature)
gx sub-issues list 123
gx sub-issues add 123 456
gx sub-issues add 123 --title "New sub-task"

# Milestones (epic equivalent)
gx milestones create --title "v2.1" --due "2026-06-01"
gx milestones issues 1

# Project board fields (auto-resolves IDs)
gx items set 123 --project-number 1 --status "In Progress" --priority "High"

# Iterations (sprint equivalent)
gx iterations list --project-number 1

# Overview (parallel fetch)
gx overview

# Attachments (undocumented GitHub endpoint, see below)
gx attachments upload chart.png                       # → url + markdown
gx comments add 123 --body "Weekly orders" --attach chart.png
gx issues create --title "Report" --body-file report.md --upload-local-images
```

## Attachments

`gx attachments upload <file>...` uploads **images and videos** the way GitHub's web uploader does and prints,
per file, `{file, url, markdown}` (JSON when piped, a table on a TTY). `markdown` is `![name](url)` for images
and the bare URL for videos (renders as a player).

The same upload is built into the write commands `issues create`, `issues edit`, `comments add` and
`comments edit`:

| Flag | Effect |
|------|--------|
| `--attach <file>` (repeatable) | Upload the image or video and append one Markdown line per file to the body. On `edit` without a new body, appends to the current body. |
| `--upload-local-images` | Upload every local **image or video** referenced as `![alt](path)` in the body (relative to the `--body-file`/`--file` directory, or to the working directory for `--body`), once per distinct file, and replace the paths with the URLs. Any other type referenced that way exits 3. `http(s)` and other URLs, fenced code (also in quotes and lists), code spans and HTML comments are left untouched; indented 4-space code blocks are not detected. The body chooses which local files are read: use it on bodies you wrote or reviewed. |

Accepted: images (png, gif, jpg, jpeg, svg, bmp, tif, tiff) up to 10 MB and videos (mp4, mov, webm) up to
100 MB (10 MB on free plans), as on GitHub's [Attaching files](https://docs.github.com/en/get-started/writing-on-github/working-with-advanced-formatting/attaching-files)
help page. Anything else is refused before any request with exit code 3.

**CSV, PDF, Office files and the other documents** on that help page can be attached **only in the GitHub web
UI** (drag the file into the comment box; it is stored under `github.com/user-attachments/files/…` through a
browser-session flow). The upload API refuses them: tested on 17 Dec 2026, csv, tsv, txt, md, json, pdf, zip,
gz, xlsx, docx and pptx all answered `422 content_type is not included in the list of allowed content types`,
and a csv was refused even sent as `application/octet-stream` or `text/plain`. gx refuses them up front, with
a message pointing to the web UI, so an earlier `--attach` image is never left uploaded and unused. For a short
table, paste it into the body as Markdown or a fenced code block.
`--dry-run` lists the intended uploads (file, size, MIME type, repository) and uploads nothing.
Uploading needs write (push) access to the repository; without it GitHub answers 404 and gx exits 2.

> [!WARNING]
> The upload endpoint (`POST https://uploads.github.com/user-attachments/assets`) is **not documented** by
> GitHub and may change without notice. Verified live on 17 Dec 2026 with png, jpg, gif, svg and mp4 (each
> download byte-identical to the original); `gh --attach` uses it for images and videos too.

> [!NOTE]
> **Privacy.** An uploaded file keeps the repository's visibility: on a private repository only people with
> access can open it; on a public repository anyone with the URL can. A file lives only while an issue or
> comment body references its URL — an upload that is never referenced is an orphan.

## Command Groups

| Group | Subcommands | API |
|-------|-------------|-----|
| `issues` | list (issues only, PRs excluded), get, create, edit (`--attach`, `--upload-local-images` on create/edit), close, reopen, assign, timeline, linked-prs, pin/unpin, lock/unlock | REST + GraphQL |
| `sub-issues` | list, add, remove, reorder | **GraphQL** |
| `milestones` | list, get, create, edit, close, reopen, issues | REST |
| `iterations` | list, current | **GraphQL** |
| `items` | add, set, clear, archive | **GraphQL** |
| `board` | list, fields | **GraphQL** |
| `bulk` | edit, close | REST |
| `comments` | list, add, edit, delete (`--attach`, `--upload-local-images` on add/edit) | REST |
| `attachments` | upload (images and videos only) | REST (undocumented uploads endpoint) |
| `labels` | list, create, delete | REST |
| `search` | (text + filters) | REST |
| `overview` | (parallel health snapshot) | REST |
| `config` | add, remove, list, use, current | local |
| `open` | (browser / --url) | local |

## License

MIT
