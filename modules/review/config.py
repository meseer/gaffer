#!/usr/bin/env python3
"""Parse optional `.github/gaffer.yml` without external YAML dependencies (Python 3.9+).

Supported schema (two-level mapping of scalars, inline lists, and block lists):

    review:
      backends: [antigravity, claude]
      high_risk:
        - src/queries.ts
        - src/people.ts
      light:
        - generated/*

When run as a script, merges `.github/gaffer.yml` with workflow inputs in env
(`HIGH_RISK_GLOBS`, `LIGHT_GLOBS`, `BACKENDS`) and emits a JSON object on stdout:
    {"high_risk_globs": "...", "light_globs": "...", "backends": "[...]"}
"""

from __future__ import annotations

import json
import os
import re
import sys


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


def _parse_inline_list(val: str) -> list[str]:
    inner = val.strip()[1:-1].strip()
    if not inner:
        return []
    return [_unquote(part) for part in inner.split(",") if _unquote(part)]


def parse_gaffer_yml(text: str) -> dict[str, dict[str, str | list[str]]]:
    """Parse the small two-level YAML subset used by `.github/gaffer.yml`."""
    data: dict[str, dict[str, str | list[str]]] = {}
    section = ""
    current_list_key = ""

    for raw in text.splitlines():
        cleaned = _strip_comment(raw).rstrip()
        if not cleaned.strip():
            continue
        indent = len(cleaned) - len(cleaned.lstrip(" "))
        stripped = cleaned.strip()

        if indent == 0:
            current_list_key = ""
            if stripped.endswith(":"):
                section = stripped[:-1].strip()
                data.setdefault(section, {})
            else:
                section = ""
            continue

        if not section:
            continue

        if stripped.startswith("- ") or stripped == "-":
            if current_list_key:
                item = _unquote(stripped[1:].strip())
                if item:
                    existing = data[section].setdefault(current_list_key, [])
                    if isinstance(existing, list):
                        existing.append(item)
            continue

        match = re.match(r"^([A-Za-z0-9_-]+)\s*:\s*(.*)$", stripped)
        if not match:
            continue
        key, val = match.group(1), match.group(2).strip()
        if val == "":
            data[section][key] = []
            current_list_key = key
        elif val.startswith("[") and val.endswith("]"):
            data[section][key] = _parse_inline_list(val)
            current_list_key = ""
        else:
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
        with open(path) as f:
            cfg = parse_gaffer_yml(f.read())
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
