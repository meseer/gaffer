#!/usr/bin/env python3
"""Detect which AI provider authored a PR and plan adversarial reviewer order.

    gh api repos/$REPO/pulls/$NUM/commits --paginate | jq -s 'add // []' | \
      BACKENDS='["antigravity","codex","claude"]' EXCLUDE_AUTHOR=true \
      python3 modules/providers/author.py

Prints key=value lines for GITHUB_OUTPUT:
  author_provider=claude|codex|antigravity|
  provider_order=["antigravity","codex"]
  use_antigravity=true|false
  use_codex=true|false
  use_claude=true|false
"""

import json
import os
import re
import sys

VALID_PROVIDERS = ("antigravity", "codex", "claude")

PATTERNS = (
    ("claude", re.compile(r"(?:noreply@anthropic\.com|\bclaude\b|\banthropic\b)", re.IGNORECASE)),
    ("codex", re.compile(r"(?:noreply@openai\.com|\bcodex\b|\bopenai\b)", re.IGNORECASE)),
    ("antigravity", re.compile(r"(?:\bantigravity\b|\bgemini\b|noreply@google\.com)", re.IGNORECASE)),
)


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


def detect_provider(commits: list[dict]) -> str:
    """Return the provider that authored the PR (newest detected commit wins)."""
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
    """Compute ordered reviewer providers for a round."""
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
        cleaned = list(VALID_PROVIDERS)

    if exclude_author and author_provider in cleaned and len(cleaned) > 1:
        cleaned = [p for p in cleaned if p != author_provider]
    return cleaned


def main() -> int:
    raw = sys.stdin.read().strip()
    commits = json.loads(raw) if raw else []
    if not isinstance(commits, list):
        commits = []
    author_provider = detect_provider(commits)
    backends_raw = os.environ.get("BACKENDS") or '["antigravity","codex","claude"]'
    backends = json.loads(backends_raw)
    exclude_author = os.environ.get("EXCLUDE_AUTHOR", "true").lower() not in ("false", "0", "no")
    override = os.environ.get("BACKEND_OVERRIDE", "auto")
    order = plan_backends(backends, author_provider, exclude_author, override)

    print(f"author_provider={author_provider}")
    print(f"provider_order={json.dumps(order, separators=(',', ':'))}")
    for p in VALID_PROVIDERS:
        print(f"use_{p}={'true' if p in order else 'false'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
