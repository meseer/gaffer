#!/usr/bin/env python3
"""Parse and strictly validate the `steward:` section of optional `.github/gaffer.yml`."""

from __future__ import annotations

import json
import os
import sys

# Reuse the shared strict YAML parser from modules/gaffer_yml.py (avoids `config` name collision).
_MODULES_DIR = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
if _MODULES_DIR not in sys.path:
    sys.path.insert(0, _MODULES_DIR)
import gaffer_yml  # noqa: E402

VALID_STEWARD_KEYS = frozenset({
    "tracker",
    "backend",
    "linear_team",
    "linear_project",
    "review_marker",
    "cloudflare_account",
    "cloudflare_api_script",
    "areas",
})
VALID_TRACKERS = frozenset({"auto", "github", "linear"})
VALID_BACKENDS = frozenset({"auto", "antigravity", "claude"})
SCALAR_KEYS = VALID_STEWARD_KEYS - {"areas"}


def parse_areas(items: list[str]) -> list[dict]:
    """Parse `Name: path1, path2` (or bare `path`) entries into area dicts."""
    areas: list[dict] = []
    for raw in items:
        raw = str(raw).strip()
        if not raw:
            continue
        if ":" in raw:
            name, rest = raw.split(":", 1)
            paths = [p.strip().rstrip("/") for p in rest.split(",") if p.strip()]
            name = name.strip()
        else:
            name = raw.rstrip("/")
            paths = [name]
        if not name or not paths:
            raise ValueError(f"invalid steward area entry {raw!r} (expected 'Name: path1, path2')")
        areas.append({"name": name, "paths": paths})
    return areas


def validate_steward_section(steward: dict[str, str | list[str]]) -> dict:
    """Validate keys and values under `steward:` in `.github/gaffer.yml`."""
    for key, val in steward.items():
        if key not in VALID_STEWARD_KEYS:
            raise ValueError(
                f"unknown key {key!r} under 'steward' (valid: {', '.join(sorted(VALID_STEWARD_KEYS))})"
            )
        if key == "areas":
            if not isinstance(val, list):
                raise ValueError(f"'steward.areas' must be a list (got scalar {val!r})")
        elif isinstance(val, list):
            raise ValueError(f"'steward.{key}' must be a scalar string, not a list")

    tracker = str(steward.get("tracker") or "auto").strip().lower()
    if tracker not in VALID_TRACKERS:
        raise ValueError(f"invalid steward.tracker {tracker!r} (valid: {', '.join(sorted(VALID_TRACKERS))})")

    backend = str(steward.get("backend") or "auto").strip().lower()
    if backend not in VALID_BACKENDS:
        raise ValueError(f"invalid steward.backend {backend!r} (valid: {', '.join(sorted(VALID_BACKENDS))})")

    areas_raw = steward.get("areas") or []
    areas = parse_areas(areas_raw if isinstance(areas_raw, list) else [])

    return {
        "tracker": tracker,
        "backend": backend,
        "linear_team": str(steward.get("linear_team") or "").strip(),
        "linear_project": str(steward.get("linear_project") or "Codebase health").strip(),
        "review_marker": str(steward.get("review_marker") or "gaffer-review-data").strip(),
        "cloudflare_account": str(steward.get("cloudflare_account") or "").strip(),
        "cloudflare_api_script": str(steward.get("cloudflare_api_script") or "").strip(),
        "areas": areas,
    }


def load_steward_config(path: str = "", overrides: dict[str, str] | None = None) -> dict:
    """Load optional `.github/gaffer.yml` and apply explicit workflow input overrides."""
    parsed: dict[str, dict[str, str | list[str]]] = {}
    if path and os.path.isfile(path):
        with open(path) as f:
            parsed = gaffer_yml.parse_gaffer_yml(f.read())
    steward = dict(parsed.get("steward") or {})
    for key, val in (overrides or {}).items():
        val = (val or "").strip()
        if not val:
            continue
        if key == "areas":
            steward[key] = [line.strip() for line in val.splitlines() if line.strip() and not line.strip().startswith("#")]
        else:
            steward[key] = val
    return validate_steward_section(steward)


def resolve_tracker_mode(configured: str, env=os.environ) -> str:
    """Resolve `auto` -> `linear` if Linear app credentials are set, else `github`."""
    if configured == "auto":
        if env.get("LINEAR_CLIENT_ID") and env.get("LINEAR_CLIENT_SECRET"):
            return "linear"
        return "github"
    return configured


def main() -> int:
    path = sys.argv[1] if len(sys.argv) > 1 else ""
    overrides = {
        "tracker": os.environ.get("STEWARD_TRACKER", ""),
        "backend": os.environ.get("STEWARD_BACKEND", ""),
        "linear_team": os.environ.get("STEWARD_LINEAR_TEAM", ""),
        "linear_project": os.environ.get("STEWARD_LINEAR_PROJECT", ""),
        "review_marker": os.environ.get("STEWARD_REVIEW_MARKER", ""),
        "cloudflare_account": os.environ.get("STEWARD_CLOUDFLARE_ACCOUNT", ""),
        "cloudflare_api_script": os.environ.get("STEWARD_CLOUDFLARE_API_SCRIPT", ""),
    }
    try:
        cfg = load_steward_config(path, overrides)
    except ValueError as err:
        print(f"Invalid steward config: {err}", file=sys.stderr)
        return 1
    cfg["resolved_tracker"] = resolve_tracker_mode(cfg["tracker"])
    print(json.dumps(cfg))
    return 0


if __name__ == "__main__":
    sys.exit(main())
