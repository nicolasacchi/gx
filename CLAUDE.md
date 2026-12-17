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

| Flag | Default | Description |
|------|---------|-------------|
| `--owner` | `GX_OWNER` | GitHub org/user |
| `--repo` | `GX_REPO` | Repository name |
| `--token` | `GITHUB_TOKEN` / gh auth | GitHub token |
| `--project` | — | Named project from config |
| `--json` | false | Force JSON output |
| `--jq` | — | gjson filter path |
| `--limit` | 50 | Max results |
| `--verbose` | false | Print requests to stderr |
| `--quiet` | false | Suppress non-error output |
| `--yes` / `--confirm` | false | Confirm destructive operations (`bulk close/edit`, `comments delete`) |
| `--dry-run` | false | Enforced in the client for EVERY write (REST POST/PATCH/PUT/DELETE, GraphQL mutations) and for the local `config add/remove/use` writes: prints the intended mutation to stderr and exits 0 without sending. Reads (GET, GraphQL queries) still run. A command with several mutations stops at, and shows, the first one. Position-independent: `gx --dry-run items set …`, `gx items --dry-run set …` and `gx items set … --dry-run` are equivalent (tested) |

## Commands

### issues (REST)
```bash
gx issues list --label "type:bug" --state open --milestone "v2.1"
gx issues get 123
gx issues types                                   # list valid org issue types for --type
gx issues create --title "Fix" --type "Bug" --label "type:bug" --milestone "v2.1"
gx issues create --title "Multi" --assignee alice --assignee bob   # multiple assignees
gx issues create --title "Full" --type "Task" --project-number 3 --status "Backlog" \
  --priority "High" --field "Component" --value "TECH"   # create + add to board + set fields in one call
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
Other board fields are set with `items set` — together they let you fill every writable field
on a task from the CLI. (`gx issues assign` is **deprecated** → use `edit --add-assignee`.)

### sub-issues (GraphQL — the killer feature)
```bash
gx sub-issues list 123
gx sub-issues add 123 456                           # link existing
gx sub-issues add 123 --title "New task" --label "type:sub-task"  # create + link
gx sub-issues remove 123 456
gx sub-issues reorder 123 456 --after 789
```

### milestones (REST — epic equivalent)
```bash
gx milestones list
gx milestones create --title "CoMarketing" --due "2026-06-01"
gx milestones close 1
gx milestones issues 1
```

### iterations (GraphQL — sprint equivalent)
```bash
gx iterations list --project-number 1
gx iterations current --project-number 1
```

### items (GraphQL — auto-resolves field/option IDs)
```bash
gx items get 123 --project-number 1                   # read current board field values (read-modify-write)
gx items add-draft --project-number 1 --title "Spike" --body "notes"   # board-only draft item
gx items convert-draft PVTI_xxx --project-number 1    # promote a draft to a real repo issue
gx items set 123 --project-number 1 --status "In Progress"
gx items set 123 --project-number 1 --priority "High" --points 5
gx items set 123 --project-number 1 --iteration "Sprint 46"
gx items set 123 --project-number 1 --field "Component" --value "TECH" --field "Jira Key" --value "MLF-1"  # repeatable pairs
gx items set 123 --project-number 1 --field "Target date" --value "2026-06-01"  # DATE fields supported
gx items set 123 --project-number 1 --status "Ready" --add-if-missing            # add to board if not an item yet
gx items clear 123 --project-number 1 --field "Story Points"
```

`items set` dispatches `--field/--value` by the field's declared type (single-select / number / text / date / iteration), so a bad single-select option reports `option "X" not found` rather than an opaque GraphQL error. `--field`/`--value` are repeatable and must be given the same number of times.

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
gx issues timeline 123 --limit 20                    # event history (like jx changelog)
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
gx bulk edit --label "sdd:problem" --set-milestone "Triage" --yes
gx bulk close --label "sdd:problem" --reason "not_planned" --yes
gx bulk close --label "sdd:problem" --dry-run    # preview matches, send nothing
```

**Write-safety gate.** `bulk close` and `bulk edit` mutate Project #3 (the sole
source of truth for task state), so they are guarded twice: (1) they **require at
least one selector** (`--label` or `--milestone`) — an empty filter can never
resolve to "the first 100 open issues" and silently close live tickets; (2) they
**refuse unless `--yes`/`--confirm`** is passed, exiting code `6` (`write_locked`)
otherwise. `--dry-run` prints the match count and the intended change without
sending. Automation must pass `--yes` explicitly so destructive intent is
recorded on the command line. The same gate guards `comments delete`.

### comments, labels, search, overview, config, open (REST)
```bash
gx comments add 123 --file context.md
gx comments edit 456789 --body "updated"       # 456789 = comment id from `comments list`
gx comments delete 456789
gx labels list
gx search "coupon discount" --label "type:bug"
gx overview
gx config add production --owner 1000farmacie --repo 1000farmacie
gx open 123
```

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
| 2 | Auth error (401/403, GraphQL FORBIDDEN/UNAUTHORIZED) |
| 3 | Validation (400, REST 422/409, GraphQL validation-type errors) |
| 4 | Not found (404, GraphQL NOT_FOUND) |
| 5 | Rate limited (429, GraphQL RATE_LIMITED) |
| 6 | Write refused — confirmation required (`write_locked`); re-run with `--yes` |

> **Stale builds ignore `--dry-run`.** Client-level enforcement landed in 87aa343 (2026-12-04), after
> v1.1.0. A v1.1.0 binary reads `--dry-run` only in `bulk edit/close` and `comments delete`; every other
> write (e.g. `gx --dry-run items set … --status Draft`) is **applied**, in any flag position. Check
> `gx --version` and reinstall from `main` (`make install`) before relying on `--dry-run`.

Fleet-canonical table (`clicore/cierrors.ExitCodeFor`), refined locally in `APIError.ExitCode` for 422/409 and GraphQL error types (GraphQL answers HTTP 200). Auth was `3` before v1.0.0-6 (2c24f5e), now `2`. `issues list`, `milestones issues` and `bulk` skip pull requests (v1.1.0). REST API version header: `2026-03-10`.

## Architecture

```
cmd/gx/main.go               Entry point
internal/
  client/rest.go              REST API + retry/backoff (rate limits, transient 5xx)
  client/graphql.go           GraphQL API: sub-issues, iterations, project fields
  client/errors.go            APIError + ValidationError, ExitCode()
  commands/root.go            Root command, global flags, auth
  commands/*.go               One file per command group (13 groups)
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
