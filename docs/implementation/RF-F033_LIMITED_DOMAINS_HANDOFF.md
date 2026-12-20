# RF-F033 Round 4 — Limited-domains scope: continuation handoff

Written 2026-12-21 before a machine shift, mid-round. Work continues on branch
`smtp-round3-wip` (commit `e3cf38a` plus coordinator fixes). `main` stays at
`9653905` until this round completes. Delete this doc in the final round commit.

## What this round delivers (product contract)

- `domain_scope` becomes `multiple` | `limited` (legacy `single` still accepted
  by the API). **Limited** = the credential may send only as the specific
  domains the creator listed, and those domains do **not** need to be
  ownership-verified in the workspace — an explicit operator decision so a
  dedicated sending domain that was never verified still works. Applies to both
  connection types (internal + public).
- Model: `AllowedDomains pq.StringArray` (`type:text[];default:'{}'`),
  `DomainScopeLimited = "limited"`, helper `AllowsDomain` (limited:
  case-insensitive membership, empty list fails closed; legacy single: exact
  `Domain` match).
- Service: `GenerateCredentialWithOpts` gained a trailing `allowedDomains`
  param; entries are trimmed, lowercased, validated with the hostname shape
  rules, deduplicated; empty list → `ErrDomainsRequired`, invalid entry →
  `ErrInvalidDomains` naming it. `multiple` forces the list empty. Scope is
  fixed at creation (`UpdateIdentity` unchanged).
- Handler: create body gains `allowed_domains`; limited bypasses the
  `IsOwnershipVerifiedInWorkspace` gate by design; 400 on empty/invalid.
- Enforcement on BOTH listeners (`mta/submission.go`, `smtprelay/backend.go`):
  limited → `AllowsDomain` else `550 {5,7,1} "sender domain not allowed for
  this credential"`; default → tenant-verified gate then legacy single gate.
  Listed-but-unverified domains are accepted on purpose.
- Migration: upgrade step `2026-12-01-smtp-credential-limited-domains`
  backfills `single` → `limited` with `allowed_domains = ARRAY[domain]`
  (the sanctioned backfill case for upgrade steps; AutoMigrate adds the
  column). The legacy single enforcement branch is kept for tolerance.
- Frontend: the round-1 verified-domain select is deleted; the wizard offers
  **Multiple** / **Limited**; Limited reveals a free-text textarea (comma or
  newline separated, client-side normalize + invalid-entry blocking — the
  server stays the authority); list rows render `domains: a, b +N more`; legacy
  single rows keep `domain: X`; edit modal unchanged.

## State at handoff

- Branch `smtp-round3-wip` is **rebased onto `main` @ `7cd7a35`** — i.e. it
  contains the landed golangci-lint sweep (429 → 0, CI green) plus the two
  round-4 commits. One rebase conflict was resolved by hand
  (`mta/submission_test.go` fixture comment/signature — the round-4 side was
  kept). Gate results for the combined tree are in the round-4 commit message.
- Frontend: worker-verified 27/27 page tests, 162/162 full suite, `vue-tsc`
  clean; re-verified post-rebase in the round-4 commit message.
- The repo also carries `PENDING_TASKS.md` (repo-wide shift handoff from the
  lint workstream); its "pending task 2" is this round — that work is now
  done except for the checklist below.
- Known interaction (documented, intentional): the `email.Service` Data()-level
  strict-mode check (`require_domain_verification`) still applies to
  multiple-scope credentials; limited credentials bypass tenant verification
  at MAIL by design. Do not silently "fix" this.

## Continuation checklist (in order)

1. If the backend gate in the commit message is not green, fix before anything
   else.
2. Local stack (`docker compose up -d --build` + vite) → visual acceptance:
   wizard shows Multiple/Limited; Limited reveals the textarea; create a
   limited credential with an UNVERIFIED domain (e.g. `uplink.customer.test`)
   → 201; list row shows `domains: …`.
3. Live SMTP proof on :2526 (and :587): `AUTH PLAIN` → `MAIL FROM` an
   allowlisted unverified domain → expect 250; `MAIL FROM` a non-listed domain
   (even a workspace-verified one) → expect `550 5.7.1 "sender domain not
   allowed for this credential"`. Gotcha: build the AUTH payload with
   `printf '...\0%s' "$PASS"` (a `\0` inside the format string is octal).
4. Ledgers: extend the RF-F033 row in `docs/project/FEATURE_INVENTORY.md`
   (dated entry). Status stays Done → no `STATUS_HISTORY` entry per its
   append-only rules.
5. Final commit on the branch referencing RF-F033, fast-forward `main`, push,
   delete the branch. The deploy timer ships it to prod.
6. Delete this handoff doc in that final commit.

## Machine-local state not in this repo (old machine)

- Lint sweep: `C:\Users\Ibrahim\Desktop\ReForwarder-lint`, branch
  `lint-cleanup` @ `f87beb6` ("Resolve the full golangci-lint backlog: 429
  findings to 0, no suppressions") — pushed to GitHub as `refs/heads/lint-cleanup`
  before the shift (verify with `git ls-remote origin lint-cleanup`). Its final
  uncapped lint + full gate + audits were in flight; treat as needing
  re-verification before it lands on main.
- Prod ops: the Cloudflare DNS-01 token lives root-only on the VPS
  (`/opt/reforwarder/.cf-dns01-token`) — do not revoke; the monthly renewal
  cron reads it.
- Pending prod bug (flagged, unfixed): the queue-reconcile cron fails every
  run — `emails.updated_at` missing on the prod schema,
  `internal/cron/jobs/queue_reconcile.go:131`.

## Gotchas that will bite again

- Git Bash: prefix Docker runs with `MSYS_NO_PATHCONV=1`; use the
  `golang:1.27` image with the `posta-gomod` module-cache volume.
- This tree routinely carries parallel-session work: run `git status` before
  and after your changes, and commit via explicit file lists — never `-A`.
- Server hostname/domain validation is stricter than the client regex
  (consecutive dots) — the server 400 is the authority.
- The backend worker for this round was killed by a platform quota limit
  mid-verification; its edits landed complete. Spot-check coherence and absorb
  verification into a full gate rather than resuming it.
