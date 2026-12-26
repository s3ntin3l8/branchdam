# Contributing

## Setup

```bash
make install-hooks    # pre-commit + pre-push git hooks (see below -- do this before your first commit)
cd web && npm ci
```

The Go binary embeds `web/dist` via `//go:embed`. `make build`/`test`/`vet`/`golangci-lint` create a placeholder
when it's missing (`web-stub`), `make dev*` rebuild it when `web/src` is newer (`web-ensure`), and `make build-embed`
builds a binary with the real SPA embedded.

Agent and process rules (branching, worktrees, PR titles, review threads) live in [`AGENTS.md`](AGENTS.md)'s
Workflow Conventions; architecture and invariants are there too.

## Before opening a PR

```bash
make check       # lint + test + test-demo + build + golangci-lint
make check-web   # frontend: cd web && lint + typecheck + test + build
```

- `make install-hooks` wires up git hooks: `pre-commit` runs gofmt, `go vet`, `go mod tidy` and `sqlc-diff`;
  `pre-push` adds `go test -tags sqlite_fts5 -race` and `govulncheck`. `make lint` (= `pre-commit run --all-files`) rewrites files in
  your working tree and does not run tests, `govulncheck` or golangci-lint. `govulncheck` is only in the pre-push hook
  and `make vulncheck`.
- Test deadlines go through `testutil.Timeout`. On a loaded machine, or under `-race`, set
  `BRANCHDAM_TEST_TIMEOUT_SCALE` (default 1) to multiply them, e.g.
  `BRANCHDAM_TEST_TIMEOUT_SCALE=3 make test`.
- `file-length` (pre-commit hook and CI job) is a ratchet on file size: files over 1200 code lines are listed in
  [`scripts/file-length-baseline.json`](scripts/file-length-baseline.json) and may only shrink; everything else must stay
  at or under 1200. Put new code in a sibling file; after splitting a baselined file run
  `make file-length-update`. Details in AGENTS.md ("File size").
- golangci-lint is pinned by the Makefile's `GOLANGCI_LINT_VERSION` (v2 module path, matching `.golangci.yml`'s
  `version: "2"`) and by `golangci/golangci-lint-action` in CI. Bump both together.
- ExifTool is pinned in [`scripts/exiftool-version.env`](scripts/exiftool-version.env) (`EXIFTOOL_VERSION` and
  `EXIFTOOL_SHA256` from <https://exiftool.org/checksums.txt>) and installed by
  [`scripts/install-exiftool.sh`](scripts/install-exiftool.sh) across the `Dockerfile`, CI Go tests
  (`.github/ci-probe-tools.sh`), and visual checks (`.github/visual-setup.sh`). To bump it, update both values in
  `scripts/exiftool-version.env` (and bump `probe.Version` in `internal/probe/probe.go` if extracted tags change).
- `sqlc-diff` is a no-op without the `sqlc` binary. After changing a migration or query, run `sqlc generate` and
  commit `internal/db/sqlcgen/` in the same PR. CI's `sqlc diff` job (in `.github/workflows/ci.yml`) runs on
  every pull request and push to `main` with sqlc v1.31.1, and fails if the committed code differs from what
  the queries and migrations generate. To upgrade sqlc, change the job's `sqlc-version` and regenerate in the
  same PR. See [`docs/schema.md`](docs/schema.md) for the sqlc traps (ASCII-only query files, aliased
  recursive-CTE anchors).
- A browser DTO change in `internal/httpapi/*.go` needs a hand update of the matching
  `web/src/api/types/<domain>.ts` module (re-exported by the `web/src/api/types.ts` barrel) and
  `web/src/api/client.ts`; there's no generated client. Put new DTO types in the matching module and
  add a barrel line only for a new module.

## Demo instance and screenshots

`make demo` starts a throwaway branchDAM with synthetic media and a populated version graph on `127.0.0.1:3975`
(its own config, database and storage roots under `/tmp/branchdam-demo`, a clean environment, Ctrl-C deletes it).
It needs Go, `ffmpeg` and `exiftool`. With `DEMO_NOW=2026-10-15T10:00:00Z` set, the server's clock
(`internal/clock`) is frozen an hour before it (config key `clock.fixed`, accepted only with `BRANCHDAM_DEMO=1`, which
the demo sets), so every timestamp and node UUID reads the same on any day. A frozen clock does not advance: the
scan jobs on the jobs page all show one instant and a 0 s duration. The demo has no machine-learning engine: face data
is seeded (`scripts/demo/faces.mjs`), and smart search gets seeded frame vectors plus a demo-only stand-in for the
Immich ML service on `127.0.0.1:3976` (`DEMO_ML_PORT`) that answers a few canned phrases ("mountains", "sunset",
"ocean", "desert"; `scripts/demo/smartsearch.mjs`). Server code reads time through `internal/clock`
(`clock.Now` for a stored or shown time, `clock.Real` for deadlines and measurements); lint rejects `time.Now`.

The demo runs in forward-auth mode, so browsing needs no login. `DEMO_AUTH_MODE=local make demo` starts it in
`auth.mode: local` with a throwaway `BRANCHDAM_SECRET_KEY` instead, to try first-run setup and password login. That
mode skips the scans and seeded data (they need the forward-auth headers): create the account, then scan the
locations from the app. `make screenshots` and `make visual-check` need the default mode.

The screenshots and the per-change visual check run in a pinned
[visual-kit](https://github.com/s3ntin3l8/visual-kit) image (Docker) against that demo; the pages are the scenes in
`visual/scenes.json`.

| Command | What it does |
| --- | --- |
| `make screenshots` | the README images into `docs/screenshots/` (dark and light, desktop and mobile). Leave changes to existing files to the weekly refresh; commit only a new image the README references and a `presentation`-tagged scene in `visual/scenes.json` renders (the folder is replaced wholesale, so any other file is deleted) |
| `make screenshots-landing OUT=<dir>` | the landing-page stills and the asset-graph loop for personal-landing's `npm run assets:sync branchdam` |
| `make screenshots-audit AUDIT=YYYY-MM-<scope>-<topic>` | desktop, tablet and phone stills of every page into `docs/audit/assets/` (local only) |
| `make visual-check [ROUTES=a,b] [BASE=ref]` | renders the merge base and your working tree and reports what changed (`visual/.out/check/report/`); `REPEAT=2` also proves the capture repeats |

- **On a pull request** the visual check runs for UI changes (advisory) and posts its report as a comment, with a
  separate `visual / health` check for new console errors and serious axe findings.
- **Weekly refresh** (`visual-refresh.yml`, Mondays, or run it from the Actions tab): regenerates the README images
  and, only when one changed by more than the pixel tolerance, opens or updates one pull request
  (`bot/refresh-visuals`). Review the images, then merge or close it. The visual check needs no committed reference:
  it compares with the merge base, and the drift check on `main` (below) catches what lands without a check.
- **`/refresh-visuals`** (or the older `/refresh-screenshots`): comment it on a pull request (write access) to run that
  same refresh on demand, so a stale refresh pull request can be regenerated without waiting for Monday. The refresh
  pull request carries this reminder in its description.
- **Speed:** `"workers": 6` in `scenes.json` renders six shots at once against the one demo (measured on a 4-vCPU
  runner: ~13.5 min per side with 3, ~14 with 4, ~8.3 with 6, ~7.4 with 8, every shot identical); a scene whose steps
  change the demo's data needs `"serial": true` (it then renders alone, after the rest). Every push to `main` renders
  that commit once and caches it as the base, and a pull request whose merge base is cached renders only its own side (a narrowed one too). That run also checks the commit against its parent: a changed scene that the merged PR neither showed in its visual check nor declared in `visual-expect` is drift, flagged by a red `drift` check on the commit and a comment on the PR. Every report from a branch in this repository is published on its GitHub Pages site (`pr-<n>/`, `main/`), and the PR comment shows the changed shots with a link to it.
- **Expected changes:** every pull request, and every issue, that can change code carries
  `<!-- visual-expect: scene-a, scene-b -->` (scene names from `scenes.json`), or `<!-- visual-expect: none -->` when no
  screen should move. The first marker in the pull request description wins, else the first in an issue it closes, so
  don't quote an example marker above the real one. The check's comment sorts the changed scenes into expected,
  unexpected and expected-but-unchanged; an unexpected change needs a reason in the pull request or a fix.
- **Narrowed pull-request checks:** `visual.yml` sets `narrow-prs`, so a pull request renders only the scenes in its
  marker plus the `smoke-routes` set listed there (`none` renders just that set). It renders **every** scene when there
  is no marker, when a name is not a `check` scene, when it changes the render harness (`scenes.json`, hooks
  (`hooks.mjs`, `host-hooks.sh`), the `Dockerfile`, `baseHarness`/`cacheKeyFiles` paths), or when it comes from a fork.
  Both the pixels and `visual / health` cover only the rendered scenes, so the push to `main` renders everything:
  drift-check flags an undeclared pixel change there, and `visual / health` a new console error or serious axe finding
  (on the merge commit, not on the merged pull request). If the parent's render was never cached,
  that run compares the commit with itself: drift is reported as not checked and health passes without comparing.
  A narrowed check compares its scenes with a base from a full
  render, so a scene that depends on what rendered before it (`"serial": true`) can differ there without a real change.
- **`baseHarness`** renders the base with the head's `scripts/demo` and the merge base's server and web app, so a PR
  that fixes the demo isn't compared against the bug it fixes. A PR that changes `scripts/demo` together with code it
  depends on can fail to start its base demo; then every scene reports "new" (the reason is only a stderr line).
- The `storage-health` page shows the host's real disk usage, so it is in `check` and `audit` (masked) but not in the
  README or landing set. The landing loop re-encodes differently on every run, so `make screenshots` doesn't keep it
  in `docs/screenshots`.
- The asset paths in the captures read `/tmp/branchdam-demo/...`; if your shell sets `TMPDIR` to something else, run
  `TMPDIR=/tmp make screenshots` so your images match what CI renders.

## Actions cache

GitHub caps a repository's Actions cache at 10 GB and evicts the least recently used entries beyond it, base renders
included. `actions-cache-prune.yml` (weekly, when a PR closes, or from the Actions tab, where it is a dry run by
default) drops closed PRs' caches, entries unused for 3 days and all but the newest 16 base renders per ref. In the
`Dockerfile`'s final stage keep the `branchdam` binary's `COPY` below the other layers: a layer after it is rebuilt,
and cached again, on every commit.

## PR titles and branching

Branch off the latest `origin/main` (`git fetch origin && git checkout -b <branch> origin/main`); no direct commits to
`main`, one issue = one PR. PR titles need a [Conventional Commits](https://www.conventionalcommits.org/) prefix:
this repo squash-merges and release-please reads the **PR title** to cut versions and changelog entries, so an
unprefixed title silently drops out of the changelog.

## Branch protection

`main` requires these status checks: `Go (build · vet · test) / lint-and-test`,
`Web (typecheck · build) / lint-and-test`, `CodeQL`, `review / dependency-review`,
`golangci-lint`, `File length / File length` and `sqlc diff`. `strict` is `false` (branches need
not be up to date with `main` to merge) and `enforce_admins` is `false`. There are no required reviews (solo repo).

One expected wrinkle: release-please's own release PR never gets a CI check reported --
`release-please-action` opens/updates that PR using the default `GITHUB_TOKEN`, and GitHub's
Actions recursion guard means refs/PRs created by `GITHUB_TOKEN` don't trigger
`on: push`/`on: pull_request` workflows. With required status checks in place, that PR's merge
button reads as blocked/"Expected" forever, not just slow -- that's expected, not a bug. Merge
it via the "merge without waiting for requirements" path, which `enforce_admins: false` makes
available to the repo owner.

`required_conversation_resolution` is also on: every review thread (Hermes's or a human's) must
be replied to and resolved before a PR is mergeable, even with `enforce_admins: false`. Thread resolution is
GraphQL-only (`resolveReviewThread`), not a `gh pr` verb; [`AGENTS.md`](AGENTS.md)'s Workflow Conventions have the
exact commands.

## Automated review

Every non-draft PR gets an automated review from the `s3ntin3l8-hermes[bot]` GitHub App,
posted once on `opened` (or once on `ready_for_review` if the PR started as a draft). Ask for
another look at any point -- including after addressing feedback -- by commenting
`@s3ntin3l8-hermes Review` on the PR (or `@s3ntin3l8-hermes Triage` on an issue). Agents request reviews
through the Mullion review relay instead (see [`AGENTS.md`](AGENTS.md)).

Because `required_conversation_resolution` is on, any inline comment Hermes (or a human
reviewer) attaches to a review thread blocks merge until that thread is replied to and resolved.
This does *not* gate on the review's overall verdict (`APPROVED`/`CHANGES_REQUESTED`) -- a
`CHANGES_REQUESTED` review whose findings live only in the summary body, with no inline
comments, does not block. That's the deliberate trade-off: it keeps a Hermes outage from ever
wedging a merge, since a human can resolve threads without the bot.

Auto-review only runs for PRs from this repo, not forks -- `hermes.yml`'s `auto-review` job is
gated on `head.repo.full_name == github.repository`, since a `pull_request` event otherwise runs
a fork's own copy of the workflow file on the self-hosted runner (this repo is public). A
maintainer can still get a review on a fork PR by commenting `@s3ntin3l8-hermes Review` --
`issue_comment` always runs the default branch's copy of the workflow, in the base repo's
context, gated by commenter trust rather than fork origin.

## Templates

All issues and pull request descriptions must adhere to the standard templates:

- Issue blueprint: [.github/ISSUE_TEMPLATE/issue-blueprint.md](.github/ISSUE_TEMPLATE/issue-blueprint.md)
- PR template: [.github/pull_request_template.md](.github/pull_request_template.md)

The templates enforce checking all guidelines (lint, test, build, golangci-lint, codegen
contracts) before submission. Fill them in rather than skipping them.
