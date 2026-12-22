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

## ~~Pending task 1~~ DONE — CI green after the lint push

Confirmed after the push, on commit `e7cc92c` (GitHub Actions):
`Lint` — success, 2m42s (run 50671329843); `CI` — success, 6m24s
(run 50671329702). The previously red `Lint / golangci-lint (push)` check is
green. Local evidence on the same content had already shown: uncapped lint
0 issues, `go vet ./...` clean, `go test ./... -count=1` ok (66 packages,
0 FAIL).

## ~~Pending task 2~~ DONE — RF-F033 limited-domain bindings finished and merged

Completed 2026-12-23 on the new machine (branch `smtp-round3-wip`, merged to
`main`): the backend slice was already complete in the branch; the pre-shift
coordinator run verified the full dockerized gate (`go vet ./...` exit 0,
`go test ./... -count=1` 66 packages ok, 0 FAIL) plus the frontend suite
(page spec 27/27, `vue-tsc` clean), reconciled three unparam-fix collisions
from the lint sweep, and extended the RF-F033 row in
`docs/project/FEATURE_INVENTORY.md` (2026-12-22 entry). Visual acceptance
(dashboard `:9000`): Multiple/Limited wizard with the free-text allowlist
textarea, created "Team Uplink" limited on UNVERIFIED domains, list row
renders `domains: …`. Live SMTP enforcement proof (local stack):
allowlisted-but-unverified sender accepted `250` on BOTH :2526 and :587;
non-listed sender refused `550 5.7.1 "sender domain not allowed for this
credential"` on both. Original checklist for the record:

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
