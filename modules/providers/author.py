#!/usr/bin/env python3
"""Detect which AI provider authored a PR and plan adversarial reviewer order.

    gh api repos/$REPO/pulls/$NUM/commits --paginate | jq -s 'add // []' | \
      BACKENDS='["antigravity","claude"]' EXCLUDE_AUTHOR=true \
      python3 modules/providers/author.py --pr pr.json

Prints key=value lines for GITHUB_OUTPUT:
  author_provider=claude|codex|antigravity|
  demoted_provider=claude|codex|antigravity|
  provider_order=["antigravity","claude"]
  use_antigravity=true|false
  use_codex=true|false
  use_claude=true|false
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys

VALID_PROVIDERS = ("antigravity", "codex", "claude")

PROVIDER_ALIASES = {
    "antigravity": "antigravity",
    "agy": "antigravity",
    "gemini": "antigravity",
    "claude": "claude",
    "anthropic": "claude",
    "codex": "codex",
    "openai": "codex",
}

LABEL_RE = re.compile(
    r"^(?:author|authored-by|written-by|provider|agent)\s*[:/=-]\s*([a-z0-9_-]+)$",
    re.IGNORECASE,
)
BODY_MARKER_RE = re.compile(
    r"<!--\s*(?:gaffer-)?author\s*:\s*([a-z0-9_-]+)\s*-->",
    re.IGNORECASE,
)
BRANCH_PREFIX_RE = re.compile(
    r"^(antigravity|agy|gemini|claude|codex)[/_-]",
    re.IGNORECASE,
)

PATTERNS = (
    ("claude", re.compile(r"(?:noreply@anthropic\.com|\bclaude\b|\banthropic\b)", re.IGNORECASE)),
    ("codex", re.compile(r"(?:noreply@openai\.com|\bcodex\b|\bopenai\b)", re.IGNORECASE)),
    ("antigravity", re.compile(r"(?:\bantigravity\b|\bgemini\b|noreply@google\.com)", re.IGNORECASE)),
)


def _normalize_provider(token: str) -> str:
    return PROVIDER_ALIASES.get(token.strip().lower(), "")


def classify_pr_metadata(pr: dict | None) -> str:
    """Detect author provider from explicit PR signals (label, HTML marker, branch prefix)."""
    if not isinstance(pr, dict):
        return ""

    # 1. PR labels (e.g. author:antigravity, provider:claude)
    for label in pr.get("labels") or ():
        name = label.get("name") if isinstance(label, dict) else str(label or "")
        match = LABEL_RE.match(name.strip())
        if match:
            found = _normalize_provider(match.group(1))
            if found:
                return found

    # 2. Hidden HTML marker in PR body (e.g. <!-- author: antigravity -->)
    body = pr.get("body") or ""
    if body:
        match = BODY_MARKER_RE.search(body)
        if match:
            found = _normalize_provider(match.group(1))
            if found:
                return found

    # 3. Branch prefix (e.g. claude/fix-auth, agy/review-engine, codex-cleanup)
    branch = (pr.get("headRefName") or "").strip()
    if branch:
        match = BRANCH_PREFIX_RE.match(branch)
        if match:
            found = _normalize_provider(match.group(1))
            if found:
                return found

    return ""


def classify_commit(commit: dict) -> str:
    """Return the provider that authored a single commit, or '' if human/unknown."""
    c = commit.get("commit") or {}
    message = c.get("message") or ""
    trailers = "\n".join(
        line for line in message.splitlines()
        if re.match(r"^\s*(co-authored-by|authored-by|generated-by|x-agent)\s*:", line, re.IGNORECASE)
    )
    author_info = " ".join(
        str(x or "")
        for x in (
            (c.get("author") or {}).get("name"),
            (c.get("author") or {}).get("email"),
            (commit.get("author") or {}).get("login"),
        )
    )
    # Check trailers first (most explicit signal), then commit author metadata.
    for haystack in (trailers, author_info):
        if not haystack.strip():
            continue
        for provider, pattern in PATTERNS:
            if pattern.search(haystack):
                return provider
    return ""


def detect_provider(commits: list[dict], pr: dict | None = None) -> str:
    """Return the provider that authored the PR (explicit PR signals beat commit trailers)."""
    from_pr = classify_pr_metadata(pr)
    if from_pr:
        return from_pr
    for commit in reversed(commits):
        found = classify_commit(commit)
        if found:
            return found
    return ""


def plan_backends(
    backends: list[str],
    author_provider: str = "",
    exclude_author: bool = True,
    override: str = "auto",
) -> list[str]:
    """Compute ordered reviewer providers, demoting the author's provider to last resort."""
    override = (override or "auto").strip().lower()
    if override and override != "auto":
        if override not in VALID_PROVIDERS:
            raise ValueError(f"Unsupported backend override '{override}'; use auto or one of {VALID_PROVIDERS}.")
        return [override]

    cleaned: list[str] = []
    for name in backends:
        p = str(name).strip().lower()
        if p not in VALID_PROVIDERS:
            raise ValueError(f"Unknown backend '{name}'; valid options are {VALID_PROVIDERS}.")
        if p not in cleaned:
            cleaned.append(p)
    if not cleaned:
        cleaned = ["antigravity", "claude"]

    if exclude_author and author_provider in cleaned and len(cleaned) > 1:
        cleaned = [p for p in cleaned if p != author_provider] + [author_provider]
    return cleaned


def demoted_provider(
    order: list[str],
    author_provider: str = "",
    exclude_author: bool = True,
    override: str = "auto",
) -> str:
    """Return the provider demoted to last-resort same-provider fallback, or ''."""
    override = (override or "auto").strip().lower()
    if override and override != "auto":
        return ""
    if exclude_author and author_provider in order and len(order) > 1:
        return author_provider
    return ""


def main() -> int:
    parser = argparse.ArgumentParser(add_help=False)
    parser.add_argument("--pr", default="")
    args, _ = parser.parse_known_args()

    pr = None
    if args.pr and os.path.isfile(args.pr):
        with open(args.pr) as f:
            pr = json.load(f)

    raw = sys.stdin.read().strip()
    commits = json.loads(raw) if raw else []
    if not isinstance(commits, list):
        commits = []
    author_provider = detect_provider(commits, pr=pr)
    backends_raw = os.environ.get("BACKENDS") or '["antigravity","claude"]'
    backends = json.loads(backends_raw)
    exclude_author = os.environ.get("EXCLUDE_AUTHOR", "true").lower() not in ("false", "0", "no")
    override = os.environ.get("BACKEND_OVERRIDE", "auto")
    order = plan_backends(backends, author_provider, exclude_author, override)
    demoted = demoted_provider(order, author_provider, exclude_author, override)

    print(f"author_provider={author_provider}")
    print(f"demoted_provider={demoted}")
    print(f"provider_order={json.dumps(order, separators=(',', ':'))}")
    for p in VALID_PROVIDERS:
        print(f"use_{p}={'true' if p in order else 'false'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
