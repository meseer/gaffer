# `modules/` — Workflow Engine Instructions

Read root [`AGENTS.md`](../AGENTS.md), [`docs/architecture.md`](../docs/architecture.md),
and [`docs/standards.md`](../docs/standards.md) first.

## Module map

| Directory | Owns |
|---|---|
| `modules/gaffer_yml.py` | Shared strict parser for `.github/gaffer.yml` (must stay in sync with `internal/cli/doctor.go`) |
| `modules/providers/` | Model tier table (`models.json`), PR author-provider detection (`author.py`), Claude JSON/usage parser (`claude_parse.py`), quota reset parsers (`limit.py`, `codex_quota.py`) |
| `modules/review/` | PR context collector (`context.sh`), risk tiering (`default-tier.sh`), config merger (`config.py`), read-only gates (`agy_gate.py`, `claude_gate.py`), deterministic renderer (`render.py`), PR Review poster (`post.sh`), cooldown state (`quota.py`, `retry.py`), base prompt & schema |
| `modules/steward/` | Weekly due gate (`due.py`), context gatherer (`gather.py`), metrics (`metrics.py`), Cloudflare usage (`cloudflare_usage.py`), publisher (`publish.py`), forge sources (`sources/github.py`), tracker adapters (`trackers/base.py`, `github.py`, `linear.py`) |
| `modules/dependabot/` | Safe Dependabot & extra-rule squash-merge evaluator (`merge.py`) |

## Invariants & sharp edges

- **Python 3.9 stdlib-only (`MOD-1`):** Every `.py` file must include `from __future__ import annotations`, use stdlib only, and pass `/usr/bin/python3` (macOS Python 3.9.6). Enforced by `test_workflows.py`.
- **Portable macOS + Linux Bash (`MOD-2`):** Scripts run on both macOS (BSD tools, bash 3.2) and Ubuntu (GNU tools). Avoid GNU-only `base64 -w0` or `sed -i` flags; use `python3` one-liners when behavior diverges.
- **Deterministic control plane (`ORCH-1`):** AI steps only read the checkout and return structured JSON. Never pass write tokens or App private keys into AI jobs (`SEC-1`). Never rely on model-authored Markdown formatting when `prompt-base.md` is used — `render.py` owns formatting and diff-hunk validation (`ADR-0005`).
- **Read both PR endpoints (`COMPAT-4`):** Reviews can live on `pulls/{n}/reviews` (PR Reviews) or `issues/{n}/comments` (legacy/fallback). `context.sh`, `review-prepare`, and `steward/sources/github.py` must read both, ignore unsubmitted reviews (`submitted_at == null`), and sort chronologically (`seen in #17 F1`).
- **Trust boundaries (`SEC-2`):**
  - Only trust review/steward markers from `github-actions[bot]`, configured `GAFFER_BOT_LOGIN`, or the repository owner — never strangers.
  - Validate `PreToolUse` gates (`agy_gate.py`, `claude_gate.py`) against symlinks, path traversal, shell metacharacters, and `git * --output*` / `--no-index`.
  - Keep `modules/dependabot/merge.py` fail-closed: reject fork PRs, human commits, commit-SHA bumps, range prefixes, non-semver versions, major bumps (`1.x -> 2.0`, `0.x -> 1.0`), and `0.x -> 0.y` minor bumps when `dependabot.zero_minor_auto_merge: false` (read from the default branch's `.github/gaffer.yml` per `SEC-2`).
- **Codex strict JSON Schema (`MOD-5`):** OpenAI's strict JSON schema requires every declared property to appear in `required`. When adding optional fields to `modules/review/schema.json`, keep `actions/review-codex/action.yml`'s dynamic `required` expansion working and ensure `render.py` handles empty strings cleanly.
- **Tests:** Run all 4 unittest suites with `/usr/bin/python3` plus `bash -n`, `jq -e .`, and Ruby `YAML.safe_load`.
