# ADR-0005: Deterministic review renderer and native GitHub inline PR reviews

*Status: accepted — shipped in PR #17 (`modules/review/render.py`, `post.sh`, `context.sh`, `assets/avatars/`).*

## Context

Earlier versions of `gaffer` let each model compose the entire PR review comment in a
free-form Markdown `comment` field and posted it as a flat GitHub issue comment
(`POST /issues/{n}/comments`). Two problems emerged in live use:

1. **Cross-model formatting drift.** Because `prompt-base.md` previously wrapped finding
   examples in a ```` ```text ```` fence, Gemini emitted raw monospace code blocks while
   Claude emitted formatted Markdown. Reviews looked inconsistent across providers.
2. **Missing inline diff context.** Findings referenced `file:line` in prose rather than
   attaching directly to the PR diff, forcing owners to hunt back and forth between the
   conversation tab and the Files Changed tab.
3. **GitHub PR Review API fragility & downstream readers.** `POST /pulls/{n}/reviews`
   rejects the entire review with HTTP 422 if *any* inline comment targets a line outside
   the PR's right-side diff hunks or a `start_line` in a different hunk. Moreover, PR
   Reviews live on `pulls/{n}/reviews` + `pulls/{n}/comments` rather than
   `issues/{n}/comments`, and inline replies do not trigger `issue_comment` workflows.

## Decision

- **Structured JSON + deterministic renderer (`modules/review/render.py`):**
  - Extend `modules/review/schema.json` with structured finding fields (`file`, `line`,
    `start_line`, `what_happens`, `why`, `fix`) plus top-level `compatibility` and
    `outside_pr` (with `actions/review-codex/action.yml` dynamically adding all properties
    to `required` for OpenAI's strict schema validator).
  - `render.py` renders identical, clean Markdown with clickable `blob/<head>/file#L...`
    links across Antigravity, Claude, and Codex, shows `[escalated]` badges and
    unresolved `resolution` text, and renders optional 22×22 mascot badges from
    `assets/avatars/` when `review.avatar` is configured (`off` default, `by-model`,
    `random`, or named slug).
- **Hunk-validated inline PR Reviews with automatic fallback:**
  - `Verdict` downloads `diff.patch` and `prior-inline-ids.txt` from `review-context`.
  - `render.py` parses right-side diff hunks and posts findings inline **only** when the
    line (and optional `start_line`) sits inside the same hunk **and** the finding ID was
    not already posted inline in an earlier round (preventing duplicate unresolved threads
    across rounds).
  - `post.sh` posts via `POST /pulls/{n}/reviews`, includes a note reminding owners to
    reply in one PR comment to trigger the next round, and falls back automatically to
    `POST /issues/{n}/comments` with a fully expanded body if the PR Review API fails.
- **Dual-endpoint history & custom-prompt preservation:**
  - `context.sh`, `actions/review-prepare`, and `modules/steward/sources/github.py` all
    read both `issues/{n}/comments` and submitted `pulls/{n}/reviews` (plus
    `pulls/{n}/comments` in `context.sh`), sorted chronologically.
  - `review-prepare` exports `custom_prompt=true|false` when `.github/review/prompt.md`
    is present so custom-prompt repos always render `comment` verbatim.

## Consequences

- Antigravity, Claude, and Codex produce visually identical reviews with inline code
  context and clickable line links.
- Custom `.github/review/prompt.md` callers keep full backward compatibility.
- Rollback note: reverting `@v0` to a pre-`v0.4.0` tag would cause the older engine and
  steward to miss reviews posted on `pulls/{n}/reviews`.
