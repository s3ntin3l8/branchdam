# Audit reports

Each audit of this repo is one report in this folder. The report is committed, and the evidence stays local.
The `audit` skill sets the structure, naming and rules; it lives in `s3ntin3l8/ai-agent-skills`, under `plugins/audit`.

## This repo

- **Scope token:** `app`, which covers the Go server under `internal/` and `cmd/` and the SPA under `web/`, audited together. A UI-only audit uses `web`.
- **Capture:** `make screenshots-audit AUDIT=<slug>` for visual evidence, from the scenes tagged `audit` in `visual/scenes.json`. Code audits record their commands in the report instead.

## Index

| Audit | Scope | Outcome |
|---|---|---|
| [2026-12-app-code-health](2026-12-app-code-health.md) | Server and SPA correctness, workers, API contracts, maintainability, operations | 0 P0, 2 P1, 55 P2/P3; all filed as issues |
| [2026-12-app-security](2026-12-app-security.md) | Authentication, authorisation and input handling | 0 P0, 3 P1, 4 P2/P3; five fixed in their own PRs, two filed as issues |
