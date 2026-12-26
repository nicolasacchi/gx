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
| **Overview** | Impossible | `gx overview` (open issues, bugs by native type, `must-do` label, milestones) |

Use `gh` for code (PRs, CI, repos, releases, auth) and `gx` for tasks (issues + Projects v2).
Full comparison and decision guide: [`docs/gx-vs-gh.md`](docs/gx-vs-gh.md).

## Quick Start

```bash
# Auth: reuses gh CLI token automatically
gh auth login

# Or set explicitly
export GITHUB_TOKEN=ghp_...

# List issues
gx issues list --owner myorg --repo myrepo --label "type:bug"   # --full adds the issue bodies to the JSON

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

# Overview (parallel fetch): open issues, open bugs (native type "Bug"), must-do label, milestones
gx overview

# Attachments (undocumented GitHub endpoint, see below)
gx attachments upload chart.png                       # → url + markdown
gx comments add 123 --body "Weekly orders" --attach chart.png
gx issues create --title "Report" --body-file report.md --upload-local-images

# Artifacts: documents and links attached to an issue
gx artifacts create 123 plan.md report.html https://example.com/dashboard
gx artifacts get 123 1 --body-only > plan.md          # read back, edit, save again
gx artifacts edit 123 1 --body-file plan.md
```

Lists print a count line on stderr (`labels: 50`), with a note when `--limit` cut them ("there are more"). `--quiet` hides
success messages and tips, but this line and its note stay; add `2>/dev/null` to drop them, which also hides errors.

A flag given with a blank value (`--milestone "$M"` with `M` unset) exits 3 in `bulk`, `issues create`/`edit`,
`sub-issues add`, `items set`, `milestones edit` and `comments edit`, and for `--label` also in `issues list` and `search`: left out, it would make the command act on more than was asked. The same goes for one
blank occurrence of a repeated flag and for `--owner`, `--repo` and `--project`. To erase a board field use `gx items clear`.
`issues edit` and `comments edit` also refuse a body file without text, so a failed generator cannot erase what is there.

`issues create` and `sub-issues add` look up the parent, the board and its fields before they create the issue, also with
`--dry-run`. If a later step fails, the exit code is not 0 and the error gives the number of the issue that exists already.
`--dry-run` shows the first write of a command and says that more may follow.

## Artifacts

`gx artifacts` manages GitHub's [issue artifacts](https://docs.github.com/en/rest/issues/artifacts): Markdown and
HTML documents and links attached to an issue, each with a number within the issue and a version history.

| Command | What it does |
|---------|--------------|
| `list <issue>` | Number, type, name, size and URL. Bodies are left out; `--with-body` adds them. `--type` filters. |
| `get <issue> <n>` | One artifact with its body and version history; `--body-only` writes just the body, byte for byte. |
| `create <issue> <file\|url>...` | One artifact per argument, or one document from `--body` / `--body-file` (`-` = stdin) with `--name`. |
| `edit <issue> <n>` | New version from `--name` and/or `--body` / `--body-file`. The type cannot change. |
| `delete <issue> <n>` | Permanent: needs `--yes` (exit 6 otherwise). |

`.html`/`.htm` files become `embedded_html`, URLs become `link`, other text becomes `generic` (Markdown); `--type`
overrides it for documents. Binary, non-UTF-8 and empty input exits 3 before any request. When one of several
fails, gx stops there and lists what was already created. `--dry-run` shows type, name, size and target of every
write, never the content. Pull requests have no artifacts: their number exits 3.

A symlink is refused unless link and target are both Markdown or both HTML files. A link's URL is stored as given,
but messages, `--dry-run` and the `source` field show it without user name, password, query values and fragment.
`get` shows at most 100 versions. After a server or network error, `create`, `edit` and `delete` say when the change
may have been applied anyway.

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

**Markdown and HTML documents** can be attached to an issue as [artifacts](#artifacts) instead. **CSV, PDF, Office
files and the other types** on that help page can be attached **only in the GitHub web UI** (drag the file into
the comment box; it is stored under `github.com/user-attachments/files/…` through a browser-session flow). The upload API refuses them: tested on 17 Dec 2026, csv, tsv, txt, md, json, pdf, zip,
gz, xlsx, docx and pptx all answered `422 content_type is not included in the list of allowed content types`,
and a csv was refused even sent as `application/octet-stream` or `text/plain`. gx refuses them up front, with
a message pointing to `gx artifacts` or the web UI, so an earlier `--attach` image is never left uploaded and
unused. For a short table, paste it into the body as Markdown or a fenced code block.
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
| `items` | add, add-draft, convert-draft, get, set, clear, archive | **GraphQL** |
| `board` | list, fields | **GraphQL** |
| `bulk` | edit, close | REST |
| `comments` | list, add, edit, delete (`--attach`, `--upload-local-images` on add/edit) | REST |
| `artifacts` | list, get, create, edit, delete (Markdown/HTML documents and links on an issue) | REST |
| `attachments` | upload (images and videos only) | REST (undocumented uploads endpoint) |
| `labels` | list, create, delete | REST |
| `search` | (text + filters) | REST |
| `overview` | (parallel health snapshot; a count is `null` with a `*_reason` when the label or type does not exist) | REST + GraphQL |
| `config` | add, remove, list, use, current | local |
| `open` | (browser / --url) | local |

## License

MIT
