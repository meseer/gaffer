# gaffer

Shared agent automation and adversarial PR review workflows for `meseer/*` repositories.

- **Today:** Modular adversarial PR review (`review.yml` + `review-retry.yml`) running across Antigravity (`agy`), Codex, and Claude Code Actions, with automatic cross-provider selection and zero-config defaults for caller repositories.
- **Designed to grow:** Clean `modules/` separation (`modules/providers/` + `modules/review/`) so future capabilities (Linear agent workflow, weekly steward, repo guardrails) drop in beside `review/` without coupling.

See `docs/review.md` and `docs/adopting.md` once the review engine PR is merged.
