# ADR-0001: Public reusable workflows with detached pinned releases (`@v0`)

*Status: accepted — shipped in PR #1, #5, #12 (`scripts/release.sh`, MIT license).*

## Context

`gaffer` exists to share adversarial PR reviews, weekly architecture steward, and
Dependabot auto-merge across multiple `meseer/*` repositories without copying hundreds
of lines of workflow YAML into every repo.

Three constraints shaped repository visibility and versioning:

1. **GitHub Actions reusable workflow visibility.** Under a personal GitHub account,
   a *private* repository cannot be called as a reusable workflow from *other*
   repositories without enterprise org sharing or token hacks. Making `meseer/gaffer`
   **public** (under the MIT license) lets both private and public caller repos invoke
   `meseer/gaffer/.github/workflows/review.yml@v0` with zero PATs.
2. **Internal action ref drift.** Inside `.github/workflows/review.yml`, jobs call
   composite actions (`meseer/gaffer/actions/review-prepare@v0`, etc.). If a release
   tag `v0.4.0` still referenced `@v0` internally, pointing a test repo at `@v0.4.0-rc1`
   would accidentally execute `@v0`'s actions instead of the candidate's actions.
3. **Least-privilege secrets & pre-1.0 versioning.** `secrets: inherit` forwards every
   production secret from a caller repo into reusable workflows. Callers should pass
   only explicit secrets (`CLAUDE_CODE_OAUTH_TOKEN`, `GAFFER_APP_*`), and tags start at
   `v0.x.y` with floating `@v0` until the contract stabilizes for `v1`.

## Decision

- Keep `meseer/gaffer` **public** under the **MIT** license (`LICENSE`).
- Caller repos pin `@v0` by default (or an immutable `@v0.x.y-rc1` tag while testing) and
  pass only explicit secrets — never `secrets: inherit`.
- All releases are cut with `scripts/release.sh`, which checks out a detached worktree,
  rewrites every `meseer/gaffer/actions/*@v0` ref across **all** `.github/workflows/*.yml`
  files to the exact release tag, commits on that detached ref, tags `v0.x.y`, and
  optionally moves floating `v0` (`--move-major`). `main` stays on `@v0`.
- `modules/review/tests/test_workflows.py` verifies `scripts/release.sh` against a real
  temporary git repository so no workflow file is ever left unpinned.

## Consequences

- Any private or public repo adopts `gaffer` with a ~25-line caller workflow and zero
  cross-repo PATs.
- Release candidates (`@v0.x.y-rc1`) are genuinely hermetic and rollbacks move and push
  the floating tag in one command:
  `git tag -f v0 <older-tag>^{commit} && git push -f origin refs/tags/v0`.
- `meseer/gaffer` itself must never attach a self-hosted runner (see ADR-0002), because
  it is public.
