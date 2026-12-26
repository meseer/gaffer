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
import sys

_MODULES_DIR = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
if _MODULES_DIR not in sys.path:
    sys.path.insert(0, _MODULES_DIR)

from gaffer_yml import (  # noqa: E402
    VALID_AVATARS,
    VALID_BACKENDS,
    VALID_REVIEW_KEYS,
    VALID_SECTIONS,
    parse_gaffer_yml,
)


def merge_review_config(
    config: dict[str, dict[str, str | list[str]]],
    high_risk_input: str = "",
    light_input: str = "",
    backends_input: str = "",
    default_backends: str = '["antigravity","claude"]',
    avatar_input: str = "",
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

    avatar = avatar_input.strip().lower()
    if not avatar:
        cfg_avatar = review.get("avatar")
        avatar = cfg_avatar.strip().lower() if isinstance(cfg_avatar, str) and cfg_avatar.strip() else "off"
    if avatar not in VALID_AVATARS:
        raise ValueError(f"unknown review.avatar {avatar!r} (valid: {', '.join(sorted(VALID_AVATARS))})")

    return {
        "high_risk_globs": "\n".join(high_risk),
        "light_globs": "\n".join(light),
        "backends": backends,
        "avatar": avatar,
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
    try:
        merged = merge_review_config(
            cfg,
            high_risk_input=os.environ.get("HIGH_RISK_GLOBS", ""),
            light_input=os.environ.get("LIGHT_GLOBS", ""),
            backends_input=os.environ.get("BACKENDS_INPUT", ""),
            avatar_input=os.environ.get("AVATAR_INPUT", ""),
        )
    except ValueError as err:
        print(f"Invalid review config: {err}", file=sys.stderr)
        return 1
    print(json.dumps(merged))
    return 0


if __name__ == "__main__":
    sys.exit(main())
