#!/usr/bin/env python3
"""Parse local `claude -p --output-format json` output for review and steward jobs.

Outputs a JSON summary object with:
  ok            bool   whether structured_output matches the requested mode's schema shape
  result        dict|None
  model         str    resolved Claude model id (or fallback)
  usage         str    human-readable usage footer (~$x.xx · N turns · Xk uncached · Ys)
  reason        str    'ok', 'quota limit', 'not logged in', or 'failed'
  limited_until str    unix timestamp (or '0') when reason == 'quota limit', else ''
  message       str    short error detail when ok is False

Usage:
    python3 modules/providers/claude_parse.py <output.json> [--mode review|steward] [--fallback-model opus] [--stderr err.txt]
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
from datetime import datetime, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))
if _HERE not in sys.path:
    sys.path.insert(0, _HERE)

import limit as limit_mod  # noqa: E402

QUOTA_RE = re.compile(r"hit your .*limit|rate.?limit|quota|\b429\b", re.I)
RESET_RE = re.compile(r"reset_time|resets? ", re.I)
AUTH_RE = re.compile(
    r"not logged in|please run /login|run `claude login`|authentication_error|"
    r"invalid api key|oauth token.*expired|unauthorized|login required",
    re.I,
)


def _extract_result_obj(raw: object) -> dict:
    """Normalize either a single result object (`claude -p --output-format json`) or an event list."""
    if isinstance(raw, dict):
        return raw
    if isinstance(raw, list):
        for item in reversed(raw):
            if isinstance(item, dict) and item.get("type") == "result":
                return item
    return {}


def _valid_structured_output(obj: object, mode: str) -> bool:
    if not isinstance(obj, dict):
        return False
    if mode == "steward":
        return (
            isinstance(obj.get("summary"), str)
            and isinstance(obj.get("report"), str)
            and isinstance(obj.get("debt"), list)
        )
    return (
        isinstance(obj.get("verdict"), str)
        and isinstance(obj.get("findings"), list)
        and isinstance(obj.get("comment"), str)
    )


def _extract_model(res: dict, fallback: str) -> str:
    model_usage = res.get("modelUsage")
    if isinstance(model_usage, dict):
        for key in model_usage:
            if isinstance(key, str) and key.startswith("claude-"):
                return key
    return fallback


def _format_usage(res: dict) -> str:
    usage = res.get("usage") if isinstance(res.get("usage"), dict) else {}
    uncached = (
        int(usage.get("input_tokens") or 0)
        + int(usage.get("cache_creation_input_tokens") or 0)
        + int(usage.get("output_tokens") or 0)
    )
    cost = round(float(res.get("total_cost_usd") or 0.0), 2)
    turns = res.get("num_turns")
    turns_str = str(turns) if turns is not None else "?"
    duration_s = int(float(res.get("duration_ms") or 0) // 1000)
    return f"~${cost:.2f} · {turns_str} turns · {uncached // 1000}k uncached · {duration_s}s"


def parse_claude_output(
    raw_text: str,
    *,
    mode: str = "review",
    fallback_model: str = "opus",
    stderr_text: str = "",
) -> dict:
    raw_obj: object = None
    try:
        raw_obj = json.loads(raw_text) if raw_text.strip() else None
    except ValueError:
        raw_obj = None

    res = _extract_result_obj(raw_obj)
    structured = res.get("structured_output")
    is_error = bool(res.get("is_error"))
    model = _extract_model(res, fallback_model)
    usage_line = _format_usage(res) if res else "usage unavailable"

    if not is_error and _valid_structured_output(structured, mode):
        return {
            "ok": True,
            "result": structured,
            "model": model,
            "usage": usage_line,
            "reason": "ok",
            "limited_until": "",
            "message": "",
        }

    # F2: Only treat `result` prose as an error signal when `is_error` is true, so a
    # non-error review mentioning "rate limit" or "quota" (e.g. when running out of turns)
    # is never misclassified as a provider usage limit.
    error_parts: list[str] = []
    if is_error and isinstance(res.get("result"), str) and res["result"].strip():
        error_parts.append(res["result"].strip())
    if isinstance(res.get("errors"), list):
        error_parts.extend(str(e).strip() for e in res["errors"] if str(e).strip())
    if not error_parts and raw_text.strip() and not res:
        error_parts.append(raw_text.strip())
    if stderr_text.strip():
        error_parts.append(stderr_text.strip())
    error_text = "\n".join(error_parts)[:2000]

    msg_parts = list(error_parts)
    if not msg_parts and isinstance(res.get("subtype"), str) and res["subtype"].strip():
        msg_parts.append(res["subtype"].strip())
    if not msg_parts and isinstance(res.get("result"), str) and res["result"].strip():
        msg_parts.append(res["result"].strip())
    message = "\n".join(msg_parts)[:2000]

    reason = "failed"
    limited_until = ""
    if QUOTA_RE.search(error_text):
        reason = "quota limit"
        if RESET_RE.search(error_text):
            try:
                reset_dt = limit_mod.reset_at(error_text, datetime.now(timezone.utc))
                limited_until = str(int(reset_dt.timestamp()))
            except Exception:
                limited_until = "0"
        else:
            limited_until = "0"
    elif AUTH_RE.search(error_text):
        reason = "not logged in"

    return {
        "ok": False,
        "result": None,
        "model": model,
        "usage": usage_line,
        "reason": reason,
        "limited_until": limited_until,
        "message": message,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("output_file")
    parser.add_argument("--mode", choices=("review", "steward"), default="review")
    parser.add_argument("--fallback-model", default="opus")
    parser.add_argument("--stderr", default="")
    args = parser.parse_args(argv)

    raw_text = ""
    if os.path.isfile(args.output_file):
        with open(args.output_file) as f:
            raw_text = f.read()
    stderr_text = ""
    if args.stderr and os.path.isfile(args.stderr):
        with open(args.stderr) as f:
            stderr_text = f.read()

    parsed = parse_claude_output(
        raw_text,
        mode=args.mode,
        fallback_model=args.fallback_model,
        stderr_text=stderr_text,
    )
    print(json.dumps(parsed))
    return 0 if parsed["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
