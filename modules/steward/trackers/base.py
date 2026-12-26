#!/usr/bin/env python3
"""Shared data-block encoding and issue-key helpers for steward trackers."""

from __future__ import annotations

import json
import re

DEBT = "Debt"
NEXT = "Next refactor"
TYPE = "Improvement"
USAGE_LABELS = ("Bug", "Backend")
BACKLOG = "Backlog"
CANCELED = "Canceled"
PREFIX = "**Steward:**"
MEDIUM, HIGH = 3, 2
BUILDING = {"started"}
DONE = ["completed", "canceled", "duplicate"]

DATA_HEADING = "+++ Steward data"
DATA = re.compile(r"\+\+\+ Steward data\s*\n+```json\n(.*?)\n```\s*\n+\+\+\+\s*", re.S)
FILED = f"{PREFIX} Filed under the key"
KEY_COMMENT = re.compile(r"\*\*Steward:\*\* Filed under the key `([a-z0-9]+(?:-[a-z0-9]+)*)`\.")


def data_block(data: dict) -> str:
    return f"{DATA_HEADING}\n\n```json\n{json.dumps(data, separators=(',', ':'))}\n```\n\n+++\n"


def data_at(body: str):
    """Match the Steward data block at the very end of `body`, or None."""
    body = body or ""
    start = body.rfind(DATA_HEADING)
    return DATA.fullmatch(body, start) if start >= 0 else None


def read_data(body: str) -> dict | None:
    m = data_at(body)
    if not m:
        return None
    try:
        return json.loads(m.group(1))
    except ValueError:
        return None


def without_data(body: str) -> str:
    m = data_at(body)
    return (body[:m.start()] if m else body or "").rstrip() + "\n"


def key_comment(key: str) -> str:
    return f"{FILED} `{key}`."


def filed_key(comments: list[dict]) -> str | None:
    """Return the key in the oldest comment matching `key_comment`, or None."""
    for c in sorted(comments, key=lambda c: c.get("createdAt") or c.get("created_at") or ""):
        m = KEY_COMMENT.fullmatch((c.get("body") or "").strip())
        if m:
            return m.group(1)
    return None
