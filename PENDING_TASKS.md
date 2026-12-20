# PENDING_TASKS.md — desktop-shift handoff, 2026-12-21

Snapshot written while shifting machines. Everything referenced here is
committed; the only outstanding work is the two pending tasks below.

## State at this snapshot

- `main` tip lineage: `9653905` → `f291df3` → (this file's commit)
  - `9653905` — SMTP relay credentials: optional per-credential
    display-hostname override (RF-F033)
  - `f291df3` — golangci-lint backlog 429 → 0 (221 files, ~1920 insertions,
    ~1986 deletions; zero `//nolint` directives, zero lint-config changes)
- Branch `smtp-round3-wip` @ `e3cf38a` — UNFINISHED RF-F033 continuation
  (per-credential limited-domain bindings), preserved from an uncommitted
  working tree. Backend slice mid-flight; gates not run on that state.

## Pending task 1 — confirm CI green after the lint push

The lint push re-runs the `Lint / golangci-lint (push)` workflow that was
red before (264 cap-truncated findings). Local evidence on the exact pushed
content (dockerized `golang:1.27` / `golangci/golangci-lint:v2.13.2`):

- uncapped lint (`--max-issues-per-linter 0 --max-same-issues 0`): 0 issues
- `go vet ./...`: clean
- `go test ./... -count=1`: ok, 66 packages, 0 FAIL

Remaining: open the GitHub Actions tab after the push and confirm `Lint`,
`CI/backend`, `CI/frontend`, and `CI/docker` are green on the new main
commit. If anything is red, triage against the local evidence above — the
tree was verified at the same content.

## Pending task 2 — finish RF-F033 limited-domain bindings (`smtp-round3-wip`)

Checkout `smtp-round3-wip`, then:

1. Finish the backend slice: `smtp_credential` model / handler /
   `smtprelay` backend+credential / mta `submission` enforcement, plus the
   migration `steps_2026_12_01_smtp_limited_domains.go` (+test) already in
   the branch.
2. Gates, dockerized where noted: `go vet ./... && go test ./... -count=1`;
   frontend in `web/`: vitest suite + `vue-tsc`. (Frontend at the branch's
   base state was verified by its owning session: page suite 26/26, full
   suite 161/161, `vue-tsc` clean — re-run after backend changes.)
3. Ledger bookkeeping per AGENTS.md §3: README roadmap section,
   `BACKLOG.md`, `FEATURE_INVENTORY.md`, `STATUS_HISTORY.md`.
4. Merge to `main`.

## Environment notes for the new machine

- No local Go toolchain was used here; everything ran dockerized:
  `MSYS_NO_PATHCONV=1 docker run --rm -v "<repo>:/app" -v
  gomodcache:/go/pkg/mod -v gobuildcache:/root/.cache/go-build -w /app
  golang:1.27 sh -c "..."` (the named volumes keep compile caches warm).
- Lint image: `golangci/golangci-lint:v2.13.2` has NO entrypoint — call
  `golangci-lint run ...` explicitly inside `sh -c`.
- Line endings: repo blobs are LF (`.gitattributes` `* text=auto`). On
  Windows, set repo-locally `git config core.autocrlf false && git config
  core.eol lf` and re-materialize (`git checkout -f HEAD -- .`) if the tree
  was checked out with `autocrlf=true` — otherwise gofmt false-positives
  flood lint runs (920 of 1251 in one measurement here).
- The Windows system gitconfig sets `autocrlf=true` globally and wins over
  `-c` overrides; only the repo-local config fixes it.

## On this desktop only (NOT in git)

- `deep-research-report.md` (repo root of the main checkout) — untracked
  research document, deliberately left out of all commits. Copy it manually
  if it is still needed.
