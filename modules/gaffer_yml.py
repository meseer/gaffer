#!/usr/bin/env python3
"""Shared strict parser for optional `.github/gaffer.yml` (stdlib-only, Python 3.9+).

Supported schema (two-level mapping of scalars, block lists, or single-line inline lists):

    review:
      backends: [antigravity, claude]
      high_risk:
        - src/queries.ts
      light:
        - generated/*
    steward:
      tracker: auto
      areas:
        - "Core API: src/"

Unknown sections, tab indentation, multiline inline lists, and invalid review keys raise
ValueError with the offending line number rather than being ignored silently.
"""

from __future__ import annotations

import re

VALID_SECTIONS = frozenset({"review", "steward", "linear", "dependabot"})
VALID_REVIEW_LIST_KEYS = frozenset({"backends", "high_risk", "light"})
VALID_REVIEW_SCALAR_KEYS = frozenset({"avatar"})
VALID_REVIEW_KEYS = VALID_REVIEW_LIST_KEYS | VALID_REVIEW_SCALAR_KEYS
VALID_DEPENDABOT_SCALAR_KEYS = frozenset({"zero_minor_auto_merge"})
VALID_DEPENDABOT_KEYS = VALID_DEPENDABOT_SCALAR_KEYS
VALID_BOOLEANS = frozenset({"true", "false"})
VALID_BACKENDS = frozenset({"antigravity", "claude", "codex"})
VALID_AVATARS = frozenset({
    "off",
    "by-model",
    "random",
    "film-owl",
    "film-bot",
    "film-cat",
    "film-lantern",
    "soccer-bulldog",
    "soccer-owl",
    "soccer-bot",
    "soccer-fox",
})


def _strip_comment(line: str) -> str:
    in_single = False
    in_double = False
    for i, ch in enumerate(line):
        if ch == "'" and not in_double:
            in_single = not in_single
        elif ch == '"' and not in_single:
            in_double = not in_double
        elif ch == "#" and not in_single and not in_double and (i == 0 or line[i - 1].isspace()):
            return line[:i]
    return line


def _unquote(val: str) -> str:
    val = val.strip()
    if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
        return val[1:-1]
    return val


def _parse_inline_list(val: str, line_no: int) -> list[str]:
    inner = val.strip()[1:-1].strip()
    if not inner:
        return []
    items = []
    for part in inner.split(","):
        item = _unquote(part)
        if not item:
            raise ValueError(f"line {line_no}: empty item in inline list")
        items.append(item)
    return items


def parse_gaffer_yml(text: str) -> dict[str, dict[str, str | list[str]]]:
    """Strictly parse `.github/gaffer.yml`, raising ValueError with line numbers on mistakes."""
    data: dict[str, dict[str, str | list[str]]] = {}
    section = ""
    current_list_key = ""

    for line_no, raw in enumerate(text.splitlines(), start=1):
        if "\t" in raw:
            raise ValueError(f"line {line_no}: tabs are not supported in gaffer.yml; use spaces")
        cleaned = _strip_comment(raw).rstrip()
        if not cleaned.strip():
            continue
        indent = len(cleaned) - len(cleaned.lstrip(" "))
        stripped = cleaned.strip()

        if indent == 0:
            current_list_key = ""
            if not stripped.endswith(":"):
                raise ValueError(f"line {line_no}: expected top-level section ending with ':' (got {stripped!r})")
            sec = stripped[:-1].strip()
            if sec not in VALID_SECTIONS:
                raise ValueError(
                    f"line {line_no}: unknown top-level section {sec!r} (valid: {', '.join(sorted(VALID_SECTIONS))})"
                )
            section = sec
            data.setdefault(section, {})
            continue

        if not section:
            raise ValueError(f"line {line_no}: indented line outside any section")

        if stripped.startswith("- ") or stripped == "-":
            if not current_list_key:
                raise ValueError(f"line {line_no}: unexpected list item outside a list key")
            item = _unquote(stripped[1:].strip())
            if not item:
                raise ValueError(f"line {line_no}: empty list item")
            if section == "review" and current_list_key == "backends":
                if item.lower() not in VALID_BACKENDS:
                    raise ValueError(
                        f"line {line_no}: unknown backend {item!r} (valid: {', '.join(sorted(VALID_BACKENDS))})"
                    )
                item = item.lower()
            existing = data[section].setdefault(current_list_key, [])
            if isinstance(existing, list):
                existing.append(item)
            continue

        match = re.match(r"^([A-Za-z0-9_-]+)\s*:\s*(.*)$", stripped)
        if not match:
            raise ValueError(f"line {line_no}: unsupported YAML syntax {stripped!r}")
        key, val = match.group(1), match.group(2).strip()

        if section == "review" and key not in VALID_REVIEW_KEYS:
            raise ValueError(
                f"line {line_no}: unknown key {key!r} under 'review' (valid: {', '.join(sorted(VALID_REVIEW_KEYS))})"
            )
        if section == "dependabot" and key not in VALID_DEPENDABOT_KEYS:
            raise ValueError(
                f"line {line_no}: unknown key {key!r} under 'dependabot' (valid: {', '.join(sorted(VALID_DEPENDABOT_KEYS))})"
            )

        if val.startswith("[") and not val.endswith("]"):
            raise ValueError(f"line {line_no}: multiline inline lists are not supported; use block list syntax (- item)")

        if val == "":
            if section == "review" and key in VALID_REVIEW_SCALAR_KEYS:
                raise ValueError(f"line {line_no}: 'review.{key}' must be a scalar string, not a list")
            if section == "dependabot" and key in VALID_DEPENDABOT_SCALAR_KEYS:
                raise ValueError(f"line {line_no}: 'dependabot.{key}' must be a boolean (true or false), not a list")
            data[section][key] = []
            current_list_key = key
        elif val.startswith("[") and val.endswith("]"):
            if section == "review" and key in VALID_REVIEW_SCALAR_KEYS:
                raise ValueError(f"line {line_no}: 'review.{key}' must be a scalar string, not a list")
            if section == "dependabot" and key in VALID_DEPENDABOT_SCALAR_KEYS:
                raise ValueError(f"line {line_no}: 'dependabot.{key}' must be a boolean (true or false), not a list")
            items = _parse_inline_list(val, line_no)
            if section == "review" and key == "backends":
                normalized = []
                for item in items:
                    if item.lower() not in VALID_BACKENDS:
                        raise ValueError(
                            f"line {line_no}: unknown backend {item!r} (valid: {', '.join(sorted(VALID_BACKENDS))})"
                        )
                    normalized.append(item.lower())
                items = normalized
            data[section][key] = items
            current_list_key = ""
        else:
            if section == "review" and key in VALID_REVIEW_LIST_KEYS:
                raise ValueError(f"line {line_no}: 'review.{key}' must be a list (got scalar {val!r})")
            scalar = _unquote(val)
            if section == "review" and key == "avatar":
                scalar = scalar.lower()
                if scalar not in VALID_AVATARS:
                    raise ValueError(
                        f"line {line_no}: unknown review.avatar {scalar!r} (valid: {', '.join(sorted(VALID_AVATARS))})"
                    )
            if section == "dependabot" and key == "zero_minor_auto_merge":
                scalar = scalar.lower()
                if scalar not in VALID_BOOLEANS:
                    raise ValueError(
                        f"line {line_no}: invalid dependabot.zero_minor_auto_merge {scalar!r} (valid: true, false)"
                    )
            data[section][key] = scalar
            current_list_key = ""

    return data
