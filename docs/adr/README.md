# Architecture Decision Records (ADRs)

Durable records of architectural and product decisions in `gaffer` that involved real
trade-offs. Every ADR explains the **Context** (constraints & options considered),
**Decision**, and **Consequences** so future contributors and AI agents do not
re-litigate settled design boundaries.

## Index

| ADR | Title | Status |
|---|---|---|
| [ADR-0001](0001-public-reusable-workflows-and-pinned-releases.md) | Public reusable workflows with detached pinned releases (`@v0`) | Accepted |
| [ADR-0002](0002-read-only-ai-boundary-and-runner-isolation.md) | Strict read-only AI boundary and macOS LaunchDaemon runner isolation | Accepted |
| [ADR-0003](0003-go-cli-and-zero-token-tui-plugins.md) | Zero-dependency Go CLI and zero-token ambient TUI status plugins | Accepted |
| [ADR-0004](0004-split-review-app-and-per-repo-merge-app.md) | Separate per-account review App and per-repo Dependabot merge App | Accepted |
| [ADR-0005](0005-deterministic-renderer-and-inline-pr-reviews.md) | Deterministic review renderer and native GitHub inline PR reviews | Accepted |
| [ADR-0006](0006-per-mac-runner-logins-and-direct-cli-execution.md) | Per-Mac runner logins and direct CLI execution for all providers | Accepted |
| [ADR-0007](0007-worktree-auto-pr-and-zero-friction-defaults.md) | Detached-worktree auto-PR scaffolding and zero-friction defaults | Accepted |

## When to write a new ADR

Add `docs/adr/NNNN-<short-slug>.md` (and add a row to the table above) in the same PR
whenever a change:
- Introduces or changes a security, auth, or process-isolation boundary.
- Picks a durable language, storage, or protocol contract that callers depend on.
- Settles a trade-off where a reasonable newcomer might otherwise suggest the opposite.

Keep each ADR concise: `Status` line, `## Context`, `## Decision`, `## Consequences`.
Every ADR file in `docs/adr/` must appear in the index table above (checked by
`modules/review/tests/test_workflows.py`).
