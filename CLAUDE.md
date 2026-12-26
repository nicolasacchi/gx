# CLAUDE.md — gx

Go CLI for GitHub Projects management. Handles sub-issues, iterations (sprints), milestones (epics), and project board field updates — everything `gh` CLI can't do. Dual REST + GraphQL API client. Auto-JSON on pipe, gjson filtering, TTY tables.

**API**: GitHub REST API v3 + GitHub GraphQL API. Auth via `gh auth token`, `GITHUB_TOKEN`, or config file.

## Authentication

Resolution order (first non-empty wins):

1. `--token` flag
2. `GITHUB_TOKEN` env var
3. `gh auth token` (reads from gh CLI's stored credentials)
4. `~/.config/gx/config.toml` — project from `--project` flag, then `default_project`

## Global Flags

Subcommand help pages only name these flags (`cobrahelp.Compact` in `root.go`, generated from the definitions); `gx --help` describes them. A flag whose value needs more than its type gets a short text there.

| Flag | Default | Description |
|------|---------|-------------|
| `--owner` | `GX_OWNER` | GitHub org/user |
| `--repo` | `GX_REPO` | Repository name |
| `--token` | `GITHUB_TOKEN` / gh auth | GitHub token |
| `--project` | — | Named project from config |
| `--json` | false | Force JSON output |
| `--jq` | — | gjson filter path |
| `--limit` | 50 | Max results. `0` = all, over as many pages as needed (`search`: up to the 1,000 results GitHub returns). When the limit stops `issues list`, `milestones issues`, `board list`, `labels list`, `comments list`, `milestones list`, `issues timeline` or `issues linked-prs`, stderr says "there are more"; `search` prints the total |
| `--verbose` | false | Print requests to stderr |
| `--quiet` | false | Suppress success messages and tips. The count line of a list (`labels: 50`) and the note on it that the list was cut ("there are more") stay on stderr, so a script can see an incomplete list |
| `--yes` / `--confirm` | false | Confirm destructive operations (`bulk close/edit`, `comments delete`, `artifacts delete`) |
| `--dry-run` | false | Enforced in the client for EVERY write (REST POST/PATCH/PUT/DELETE, GraphQL mutations, attachment uploads) and for the local `config add/remove/use` writes: prints the intended mutation to stderr and exits 0 without sending. Reads (GET, GraphQL queries) still run. A command with several mutations stops at, and shows, the first one, with a note that more may follow (`artifacts create` shows them all). Position-independent: `gx --dry-run items set …`, `gx items --dry-run set …` and `gx items set … --dry-run` are equivalent (tested) |

## Commands

### issues (REST)
```bash
gx issues list --label "type:bug" --state open --milestone "v2.1"   # no bodies in the JSON; --full adds them
gx issues get 123
gx issues types                                   # list valid org issue types for --type
gx issues create --title "Fix" --type "Bug" --label "type:bug" --milestone "v2.1"
gx issues create --title "Multi" --assignee alice --assignee bob   # multiple assignees
gx issues create --title "Full" --type "Task" --project-number 3 --status "Backlog" \
  --priority "High" --field "Component" --value "API"   # create + add to board + set fields in one call
gx issues create --title "Sub-task" --type "Task" --parent 456    # create + link as sub-issue
gx issues edit 123 --title "Updated" --body-file notes.md --type "Bug" --milestone "v2.1"
gx issues edit 123 --assignee alice --assignee bob   # replace assignee set
gx issues edit 123 --add-assignee carol --remove-assignee bob --add-label "must-do"
gx issues edit 123 --state closed
gx issues close 123 --reason "not planned"
gx issues transfer 123 --to-repo other-repo   # move to another repo (same owner)
gx issues develop 123 --name 123-fix-login     # create a branch linked to the issue
```

`create` and `edit` cover every issue-native field: `--title`, `--body`/`--body-file`,
`--type` (org issue type — `gx issues types` lists valid names), `--assignee` (repeatable;
replaces the set), `--add-assignee`/`--remove-assignee`, `--milestone`/`--remove-milestone`,
`--add-label`/`--remove-label`, and `--state open|closed`. `edit` echoes the updated issue as
JSON (so `--jq` works) and warns when a requested assignee was silently dropped by GitHub.
`create --project-number N` additionally adds the new issue to a board and applies
`--status`/`--priority`/`--points`/`--iteration` + repeatable `--field`/`--value` in one call.
Those board flags without `--project-number`, a blank `--title`/`--body`/`--body-file`/`--type`/`--milestone`/`--label`/`--assignee` or
`--status`/`--priority`/`--iteration`/`--field`/`--value` and a `--points` that is not a finite number exit 3 before the
issue is created. The parent, the board, its fields and option names are looked up before the first write (attachment
uploads included), also under `--dry-run`. If a later step fails, `create` still prints the issue, exits non-zero and the
error names it; `sub-issues add --title` works the same way.

**Blank values** (`refuseEmptyFlags` in `internal/commands/blank.go`): a flag given but blank after trimming exits 3 and
the error names it. Lists are registered with `listVar`, whose Value remembers a blank element or occurrence (pflag drops
`--label ""`): use it for every new list flag and name the flag in `refuseEmptyFlags`. `getClient` checks `--owner`,
`--repo` and `--project`, which would fall back to the default repository.

`edit` refuses (exit 3) a blank value and a call with nothing to change, instead of reporting an update that
was not made: it cannot blank a body or a title, and `issues edit`
and `comments edit` refuse a body file without text, also next to `--attach`. `close --reason` takes `completed`, `not_planned` (or
`"not planned"`) and `duplicate`. A write on an issue that was **transferred** gets a 301 from GitHub: gx does
not follow it (Go would repeat it as a GET), it exits 3 with the new address and changes nothing.
Other board fields are set with `items set` — together they let you fill every writable field
on a task from the CLI. (`gx issues assign` is **deprecated** → use `edit --add-assignee`.)

### sub-issues (GraphQL — the killer feature)
```bash
gx sub-issues list 123
gx sub-issues add 123 456                           # link existing
gx sub-issues add 123 --title "New task" --label "type:sub-task"  # create + link
gx sub-issues remove 123 456
gx sub-issues reorder 123 456 --after 789           # or --before 789; exactly one of the two
```

### milestones (REST — epic equivalent)
```bash
gx milestones list
gx milestones create --title "Launch" --due "2026-06-01"
gx milestones close 1
gx milestones issues 1
```

### iterations (GraphQL — sprint equivalent)
```bash
gx iterations list --project-number 1
gx iterations current --project-number 1           # the one that holds today's (local) date; null between two sprints
```

### items (GraphQL — auto-resolves field/option IDs)
```bash
gx items get 123 --project-number 1                   # read current board field values (read-modify-write)
gx items add-draft --project-number 1 --title "Spike" --body "notes"   # board-only draft item
gx items convert-draft PVTI_xxx --project-number 1    # promote a draft to a real repo issue
gx items set 123 --project-number 1 --status "In Progress"
gx items set 123 --project-number 1 --priority "High" --points 5
gx items set 123 --project-number 1 --iteration "Sprint 1"
gx items set 123 --project-number 1 --field "Component" --value "API" --field "External Key" --value "ABC-1"  # repeatable pairs
gx items set 123 --project-number 1 --field "Target date" --value "2026-06-01"  # DATE fields supported
gx items set 123 --project-number 1 --field "Areas" --value "Web, App"           # MULTI_SELECT: replaces the options, comma-separated
gx items set 123 --project-number 1 --status "Ready" --add-if-missing            # add to board if not an item yet
gx items clear 123 --project-number 1 --field "Story Points"
```

`items set` dispatches `--field/--value` by the field's declared type (single-select / multi-select / number / text / date / iteration), so a bad single-select option reports `option "X" not found` rather than an opaque GraphQL error. `--field`/`--value` are repeatable and must be given the same number of times. Every name is resolved before the first write, and a blank `--value` exits 3: `items clear` erases a field.

### board (GraphQL)
```bash
gx board list
gx board fields --project-number 1
```

### items add/archive (GraphQL)
```bash
gx items add 123 --project-number 1                 # add issue to project board
gx items archive 123 --project-number 1              # archive done item
```

`items add` and `sub-issues add` are silent on stdout on success — the GraphQL mutation response is suppressed unless `--json` or `--jq` is passed explicitly. The human-readable success line still prints to stderr (`added #X to project N` / `linked: #X → sub-issue of #Y`). This keeps script logs clean when looping over many issues. Same applies to `items set`/`clear`/`archive` and `sub-issues remove`/`reorder`, which were already silent.

### issues timeline, linked-prs, pin, lock (REST + GraphQL)
```bash
gx issues timeline 123 --limit 0                     # event history, oldest first
gx issues linked-prs 123                             # PRs that reference/close this issue
gx issues pin 123                                    # pin issue
gx issues unpin 123
gx issues lock 123                                   # lock conversation
gx issues unlock 123
```

### bulk (REST — batch operations)
```bash
gx bulk edit --label "type:bug" --add-label "must-do" --remove-label "stale" --yes
gx bulk edit --milestone "v2.1" --add-label "ready" --yes
gx bulk edit --label "needs:spec" --set-milestone "Triage" --yes
gx bulk close --label "needs:spec" --reason "not_planned" --yes
gx bulk close --label "needs:spec" --dry-run    # preview matches, send nothing
```

**Write-safety gate.** `bulk close` and `bulk edit` change many issues at once (often the sole
source of truth for task state), so they are guarded twice: (1) they **require at
least one selector** (`--label` or `--milestone`), and a blank one, also next to a good one, exits 3 — an empty filter can never
resolve to "the first 100 open issues" and silently close live tickets; (2) they
**refuse unless `--yes`/`--confirm`** is passed, exiting code `6` (`write_locked`)
otherwise. `--dry-run` prints the match count and the intended change without
sending. Automation must pass `--yes` explicitly so destructive intent is
recorded on the command line. When some issues fail, the others are still processed, the `done:` line
counts both, and the exit code is that of the last error (403 → 2, 429 → 5). Removing a label that an
issue does not have is not a failure. The same gate guards `comments delete`
and `artifacts delete`.

### artifacts (REST — documents and links attached to an issue)
```bash
gx artifacts list 123                                   # number, type, name, size, url; no bodies (--with-body adds them)
gx artifacts list 123 --type plan --limit 0             # generic | plan | link | embedded_html; 0 = all
gx artifacts create 123 plan.md report.html https://example.com/dashboard
gx artifacts create 123 plan.md --type plan --name "Rollout plan"
make report | gx artifacts create 123 --body-file - --name "Report"
gx artifacts get 123 2                                  # body + versions (without their bodies)
gx artifacts get 123 2 --body-only > plan.md            # exact bytes: edit the file, then save it back
gx artifacts edit 123 2 --body-file plan.md --name "Plan v2"
gx artifacts delete 123 2 --yes                         # permanent
```

`/repos/{owner}/{repo}/issues/{n}/artifacts[/{number}]`, documented at docs.github.com/en/rest/issues/artifacts.

- **Types:** `.html`/`.htm` → `embedded_html`, http(s) URL → `link`, other text → `generic`; `--type` overrides it for
  documents only. The type cannot change afterwards; a link's new content must be an http(s) URL.
- **Names:** `--name` (one artifact) is sent as given. A name derived from a file keeps only letters, numbers, spaces
  and `. - _`, starting and ending with a letter or number (the server's rule according to `gh`'s client).
- **Checked before any request (exit 3):** unreadable, empty, binary (NUL, PDF) or non-UTF-8 input, for all inputs.
- **Symlinks:** `create` and `edit --body-file` refuse (exit 3) a symlink to a regular file unless link and target are
  both Markdown (`.md`, `.markdown`) or both HTML (`.html`, `.htm`). Pipes such as `<(command)` and `/dev/stdin` pass.
- **Link URLs:** stored as given, but shown (`--dry-run`, progress, errors, `source` in the output) without user name,
  password, query values and fragment (`redactURL`). It fails closed: a mistyped URL loses its query names too, or
  everything after the scheme. Without a scheme, the fragment is hidden after a host name and a `/` (or a port), unless
  it ends in a file extension. `get`, `list --with-body` and `--body-only` print the real body.
- **Unclear writes:** after a 5xx or network error `create`, `edit` and `delete` say on stderr that the write may have
  been applied. `delete` is retried (idempotent): a 404 on the retry exits 4 with a message that the first attempt may
  have deleted it (`APIError.AfterUnclear`).
- **Several inputs:** created in order; gx stops at the first failure and lists on stderr what was created (number,
  URL), what failed and what was not attempted. A create is never retried after a 5xx or network error.
- **Pull requests:** the endpoint answers `[]` for one, so gx looks the number up (before every write, after an empty
  list or a 404 on `get`) and exits 3. An issue that was transferred exits 3 too, naming the new one.
- **Paging:** the list has no Link header or total; gx pages until a short page or `--limit`, asking for one artifact
  over the limit so that stderr says "there are more" only when there are. `get` shows at most 100 versions, also with
  `--limit 0`; `versions_total` is the full count.
- **`--dry-run`:** the lookups run; every write is shown as method, URL, target, type, name and size, not the body
  (`client.WriteNoted`). `create` shows all its writes, not only the first.

### attachments (UNDOCUMENTED uploads endpoint)
```bash
gx attachments upload chart.png demo.mp4               # → [{file, url, markdown}]
gx attachments upload chart.png --jq '#.markdown'       # just the Markdown lines
gx issues create --title "Orders" --body "Weekly" --attach chart.png --attach trend.png
gx issues edit 123 --attach chart.png                   # no --body: appends to the CURRENT body
gx issues create --title "Report" --body-file report.md --upload-local-images
gx comments add 123 --attach chart.png                  # --attach alone is a valid comment body
gx comments add 123 --file update.md --upload-local-images
gx comments edit 456789 --attach clip.mp4               # no --body/--file: appends to the current comment
gx attachments upload chart.png --dry-run               # lists file, size, MIME, repo (+id); uploads nothing
```

Uploads go to `POST https://uploads.github.com/user-attachments/assets?name=<file>&content_type=<mime>&repository_id=<id>`
(raw bytes; `Authorization: Bearer`, `Accept: application/json`, `Content-Type: <mime>`) → `201 {"url":"https://github.com/user-attachments/assets/<uuid>"}`.
The repository id comes from `GET /repos/{owner}/{repo}` (`.id`, cached per run). It is the endpoint `gh` (2.107+) uses for
`gh issue create/comment --attach`, which sends **images and videos only** (gh also sends `Content-Type: application/octet-stream`;
the verified recipe above sends the MIME type, and both are accepted).

> **Undocumented endpoint.** GitHub does not document this API; it may change or disappear without notice.
> A `201` without a `url`, or an unexpected `404`, is the first sign — gx reports it rather than guessing.
> **Images and videos only — verified live 17 Dec 2026** on a private repo: png, jpg, gif, svg and mp4 accepted
> (each download byte-identical); csv, tsv, txt, md, json, pdf, zip, gz, xlsx, docx and pptx all `422 Validation
> Failed (content_type is not included in the list of allowed content types)`. A csv was refused even with
> `content_type=application/octet-stream` and `text/plain`, so no client change can add it. The web UI attaches
> those types through a different, browser-session flow (stored under `/user-attachments/files/<id>/<name>`),
> not reachable with a token. `gx attachments` and `--attach` therefore refuse every type that is not an image or a
> video client-side (`webOnly` in `internal/attach/attach.go`, exit 3) before any request, so an earlier `--attach`
> image is never left orphaned. The message points to the web UI and, for `.md`, `.html` and `.htm`, also to
> `gx artifacts create` (see above), which can put those documents on an issue.

> **Privacy.** An asset keeps the **repository's visibility**: on a private repo its URL answers 404 without auth
> and 302 to a signed S3 URL with auth; on a public repo anyone with the URL can fetch it. Do not attach anything
> to a public repo you would not publish. An asset lives only while a body references its URL — an upload that is
> never referenced (bare `attachments upload` you don't use, or a write that fails after the upload) is an
> **orphan**. gx lists orphaned URLs on stderr when the write after an upload fails, so they can be reused.

- **`attachments upload <file>...`**: one row per distinct file (repeats uploaded once). `markdown` is
  `![<name without extension>](<url>)` for images and the **bare URL** for videos (GitHub renders a URL alone in its
  paragraph as a player; `[clip.mp4](url)` would only be a link).
- **`--attach <file>`** (repeatable) on `issues create`, `issues edit`, `comments add`, `comments edit`: upload, then
  append one Markdown line per file (each its own paragraph). On `edit` without `--body`/`--body-file`/`--file`,
  gx reads the current body and appends to it.
- **`--upload-local-images`** (opt-in, same four commands): scans the body (`--body`/`--body-file`/`--file`) for
  inline `![alt](path)` whose path is an existing local file — relative to the **body file's directory** for a
  file, to the **working directory** for `--body` — uploads each distinct file once and replaces the targets
  (alt and title kept; a video reference becomes the bare URL). **Images and videos only:** any other type
  referenced as `![…](path)` exits 3 before any request, by name, before a byte is read. The **body** chooses which local files
  are read (absolute and `../` paths included), so use it on bodies you wrote or reviewed; each upload is echoed
  on stderr. Left alone: `http(s)://`, `//host`, `data:` and other scheme URLs, `#fragments`, fenced code (also
  inside `>` quotes and list items), code spans, HTML comments, `[links](x)`, reference-style `![a][id]`, HTML
  `<img>`. **Not detected:** indented (4-space) code blocks — an image reference there is uploaded and rewritten.
  A local-looking path that does not exist (including `chart.png#gh-dark-mode-only`) is warned about on stderr
  and kept. Needs a body (exit 3 otherwise). An `--attach` file the body already references is rewritten in
  place, not appended.
- **Types and limits** (GitHub help "Attaching files"), checked client-side before any request — anything else
  exits **3**: images `png gif jpg jpeg svg bmp tif tiff` ≤ 10 MB; videos `mp4 mov webm` ≤ 100 MB (GitHub caps
  free plans at 10 MB and answers 422). The other documented types (`pdf docx pptx xlsx xls xlsm odt fodt ods
  fods odp fodp odg fodg odf rtf doc txt md copilotmd csv tsv log json jsonc c cs cpp css drawio dmp html htm java
  js ipynb patch php cpuprofile pdb py sh sql ts tsx xml yaml yml zip gz tgz debug msg eml mp3 wav`) are web-UI
  only here (`md html htm` also as artifacts, see the note above) and exit 3 with a message saying so. `.webp` is not on the documented list and is
  refused, although `gh --attach` sends it to this endpoint. Empty files, directories and missing paths exit 3 too. A symlink must point to a file of the same
  kind by extension (a `chart.png` linking to `~/.ssh/id_rsa` exits 3); the MIME type then follows the target.
- **Exit codes:** 2 = 401/403, **and 404 on the upload** (the endpoint answers 404 when the token lacks write/push
  access — the repo itself was resolved just before); 3 = client-side validation, 413/422 from GitHub; 4 = the
  repository is not found (`GET /repos/...` 404, nothing uploaded); 5 = rate limited (429 after retries, or a
  403 with `Retry-After` after retries / `X-RateLimit-Remaining: 0`); 1 = 5xx /
  network / missing `url`. No confirmation gate (6 does not apply): every upload is explicitly requested.
- **Retries:** the upload is a non-idempotent POST — retried only on 429 / 403 + `Retry-After` (rejected, not
  processed), never on network errors or 5xx, so a retry cannot create a duplicate asset.
- **`--dry-run`:** the repository lookup (a read) still runs; then gx prints every intended upload (file, size,
  MIME, `owner/repo` and its id) and stops with exit 0 before uploading and before the issue/comment write.
- **`--verbose`:** shows the upload URL and headers with `Authorization: Bearer ***REDACTED***`; the token is
  never printed.

### comments, labels, search, overview, config, open (REST, `overview` also GraphQL)
```bash
gx comments add 123 --file context.md
gx comments edit 456789 --body "updated"       # 456789 = comment id from `comments list`
gx comments delete 456789
gx labels list
gx search "login error" --label "type:bug"
gx overview
gx config add production --owner acme --repo webapp
gx open 123
```

`issues list` and `search` leave the issue `body` out of the JSON rows, with a note on stderr: `--full` adds it, and
a `--jq` filter that names `body` keeps it. `milestones issues` and `issues get` always include it.

`overview` returns `open_issues` and `must_do_count` (one GraphQL query with `totalCount`, no pull requests),
`open_bugs` (REST `type=Bug`, the native issue type, all pages, no pull requests) and `milestones`. When the label
`must-do` or the type `Bug` does not exist the number is `null`, never 0, with `must_do_reason` / `open_bugs_reason`;
a failed request gives `<name>_error` instead.

## Output

- **TTY**: Tables (go-pretty)
- **Piped**: Always JSON
- `--json`: Force JSON on TTY
- `--jq`: gjson filter (NOT jq syntax). Array: `#.field`. Object: `#.{a:a,b:b}`

### Exit Codes

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1 | API/network error |
| 2 | Auth error (401/403 except rate-limit 403s, GraphQL FORBIDDEN/UNAUTHORIZED, 404 on an attachment upload = no write access) |
| 3 | Validation (400, REST 422/409/413, GraphQL validation-type errors, client-side attachment and artifact checks) |
| 4 | Not found (404, GraphQL NOT_FOUND) |
| 5 | Rate limited (429; 403 with `X-RateLimit-Remaining: 0` or with `Retry-After` once retries run out; GraphQL RATE_LIMITED) |
| 6 | Write refused — confirmation required (`write_locked`); re-run with `--yes` |

> **Stale builds ignore `--dry-run`.** Client-level enforcement landed after
> v1.1.0. A v1.1.0 binary reads `--dry-run` only in `bulk edit/close` and `comments delete`; every other
> write (e.g. `gx --dry-run items set … --status Draft`) is **applied**, in any flag position. Check
> `gx --version` and reinstall from `main` (`make install`) before relying on `--dry-run`.

Shared table (`clicore/cierrors.ExitCodeFor`), where 400/409/422 map to 3 (shared table since clicore v0.1.7), refined locally in `APIError.ExitCode` for 413, GraphQL error types (GraphQL answers HTTP 200) and the local kinds `validation` (3), `forbidden` (2) and `rate_limited` (5, a rate-limit 403). Auth was `3` before v1.0.0-6, now `2`. `issues list`, `milestones issues` and `bulk` skip pull requests (v1.1.0) and follow the Link header to the last page: GitHub refuses page numbers from 10,000 rows on, only its cursor goes further. REST API version header: `2026-03-10`.

## Architecture

```
cmd/gx/main.go               Entry point
internal/
  client/rest.go              REST API + retry/backoff (rate limits, transient 5xx)
  client/graphql.go           GraphQL API: sub-issues, iterations, project fields
  client/errors.go            APIError + ValidationError, ExitCode()
  client/uploads.go           RepositoryID + UploadAttachment (undocumented user-attachments endpoint)
  attach/attach.go            Uploadable types (images, videos), web-only types, MIME/limits, Markdown rendering
  attach/references.go        Finds/rewrites local ![alt](path) references (skips URLs and code)
  commands/root.go            Root command, global flags, auth
  commands/*.go               One file per command group (15 groups)
  config/config.go            TOML config, multi-project, gh auth token reuse
  output/output.go            JSON/table dispatcher, TTY detection
  output/table.go             go-pretty tables, column definitions
  output/filter.go            gjson --jq filter
```

## Dual API

- **REST** (`api.github.com/repos/{owner}/{repo}/...`): issues, milestones, labels, comments, search
- **GraphQL** (`api.github.com/graphql`): sub-issues, iterations, project fields, project items

GraphQL helpers for node ID resolution:
- `IssueNodeID(number)` → GraphQL node ID
- `ProjectNodeID(projectNumber)` → GraphQL node ID
- `getProjectFields()` → all fields with IDs and options
- `resolveOptionID(fieldName, optionName)` → auto-resolve both IDs

**Retries:** `send` (the single HTTP chokepoint) retries rate limits (429, or 403 with `Retry-After`) for any method;
network errors and 5xx only for idempotent methods (GET/HEAD/PUT/DELETE/OPTIONS) and GraphQL *queries* (read-only POSTs) — never POST/PATCH writes or GraphQL mutations; honoring `Retry-After`/`X-RateLimit-Reset` then
exponential backoff, capped at `maxRetries`/`maxBackoff`. A bare 403 (auth / hint-less
secondary limit) is **not** retried — hammering a secondary limit only extends the block.

## Building

```bash
make build    # → bin/gx
make install  # → ~/go/bin/gx
make test     # → go test ./... (unit tests for client retry/error logic + command helpers)
```

Tests live in `internal/*/`*_test.go` (no network — pure functions plus `httptest` for the
retry loop and GraphQL envelope handling; `baseURL`/`graphqlURL` are vars so tests redirect
them). CI (`.github/workflows/ci.yml`) runs build + vet + gofmt + test on push/PR.

The uploads host (`https://uploads.github.com`) is redirected only by `client.OverrideUploadsEndpoint`
(tests); there is no flag or environment variable for it in the binary. `internal/commands/testdata/`
holds a 1×1 PNG and a Markdown body for the attachment tests.
