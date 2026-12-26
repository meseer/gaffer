#!/usr/bin/env python3
"""Parse and strictly validate optional `.github/gaffer.yml` (stdlib-only, Python 3.9+).

Supported schema (two-level mapping of block or single-line inline lists):

    review:
      backends: [antigravity, claude]
      high_risk:
        - src/queries.ts
        - src/people.ts
      light:
        - generated/*

Unknown keys, tab indentation, multiline inline lists, and wrong value types raise
ValueError with the offending line number rather than being ignored silently.
"""

from __future__ import annotations

import json
import os
import re
import sys

VALID_SECTIONS = frozenset({"review", "steward", "linear"})
VALID_REVIEW_KEYS = frozenset({"backends", "high_risk", "light"})
VALID_BACKENDS = frozenset({"antigravity", "claude", "codex"})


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

        if val.startswith("[") and not val.endswith("]"):
            raise ValueError(f"line {line_no}: multiline inline lists are not supported; use block list syntax (- item)")

        if val == "":
            data[section][key] = []
            current_list_key = key
        elif val.startswith("[") and val.endswith("]"):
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
            if section == "review" and key in VALID_REVIEW_KEYS:
                raise ValueError(f"line {line_no}: 'review.{key}' must be a list (got scalar {val!r})")
            data[section][key] = _unquote(val)
            current_list_key = ""

    return data


def merge_review_config(
    config: dict[str, dict[str, str | list[str]]],
    high_risk_input: str = "",
    light_input: str = "",
    backends_input: str = "",
    default_backends: str = '["antigravity","claude"]',
) -> dict[str, str]:
    """Merge `.github/gaffer.yml` review settings with explicit workflow inputs."""
    review = config.get("review") or {}

    def _lines(val: str | list[str] | None) -> list[str]:
        if isinstance(val, list):
            return [str(x).strip() for x in val if str(x).strip()]
        if isinstance(val, str):
            return [line.strip() for line in val.splitlines() if line.strip() and not line.strip().startswith("#")]
        return []

    def _dedup(items: list[str]) -> list[str]:
        out: list[str] = []
        for item in items:
            if item not in out:
                out.append(item)
        return out

    high_risk = _dedup(_lines(review.get("high_risk")) + _lines(high_risk_input))
    light = _dedup(_lines(review.get("light")) + _lines(light_input))

    backends = backends_input.strip()
    if not backends:
        cfg_backends = review.get("backends")
        if isinstance(cfg_backends, list) and cfg_backends:
            backends = json.dumps(cfg_backends, separators=(",", ":"))
        else:
            backends = default_backends

    return {
        "high_risk_globs": "\n".join(high_risk),
        "light_globs": "\n".join(light),
        "backends": backends,
    }


def main() -> int:
    path = sys.argv[1] if len(sys.argv) > 1 else ""
    cfg: dict[str, dict[str, str | list[str]]] = {}
    if path and os.path.isfile(path):
        try:
            with open(path) as f:
                cfg = parse_gaffer_yml(f.read())
        except ValueError as err:
            print(f"Invalid {path}: {err}", file=sys.stderr)
            return 1
    merged = merge_review_config(
        cfg,
        high_risk_input=os.environ.get("HIGH_RISK_GLOBS", ""),
        light_input=os.environ.get("LIGHT_GLOBS", ""),
        backends_input=os.environ.get("BACKENDS_INPUT", ""),
    )
    print(json.dumps(merged))
    return 0


if __name__ == "__main__":
    sys.exit(main())
