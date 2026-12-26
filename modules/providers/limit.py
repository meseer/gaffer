#!/usr/bin/env python3
"""Parse usage-limit reset timestamps from provider session output.

    python3 modules/providers/limit.py < session-output

Prints the reset time as Unix epoch seconds. Recognizes ISO-8601 timestamps
(`reset_time: "2026-12-26T05:00:00Z"`, `resets at 2026-12-26T05:00Z`) and
wall-clock messages (`resets 11:50am (America/Vancouver)`, `resets Oct 7, 11am (UTC)`).
Unrecognized or implausibly distant (>8 days) messages fall back to 1 hour from now.
"""

from __future__ import annotations

import json
import re
import sys
from datetime import datetime, timedelta, timezone
from zoneinfo import ZoneInfo

FALLBACK = timedelta(hours=1)
LONGEST = timedelta(days=8)
MARGIN = timedelta(minutes=1)

ISO_RESET = re.compile(
    r'(?:reset_time"?\s*:\s*"|resets?\s+(?:at\s+)?)(\d{4}-\d\d-\d\dT\d\d:\d\d(?::\d\d)?(?:\.\d+)?Z)'
)
RESETS = re.compile(
    r"resets\s+(?:(?P<month>[A-Z][a-z]{2})[a-z]*\.?\s+(?P<day>\d{1,2}),?\s+(?:at\s+)?)?"
    r"(?P<hour>\d{1,2})(?::(?P<minute>\d{2}))?\s*(?P<ampm>[ap])\.?m\.?\s*"
    r"\((?P<zone>[A-Za-z_]+(?:/[A-Za-z_+-]+)*)\)",
    re.IGNORECASE,
)
MONTHS = ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"]


def reset_at(text: str, now: datetime) -> datetime:
    """Return the reset time named in `text` as an aware datetime; `now` must be aware."""
    iso = ISO_RESET.search(text)
    if iso:
        try:
            at = datetime.fromisoformat(iso.group(1).replace("Z", "+00:00")).astimezone(now.tzinfo or timezone.utc)
            if at - now > LONGEST:
                return now + FALLBACK
            return max(at, now) + MARGIN
        except ValueError:
            return now + FALLBACK
    m = RESETS.search(text)
    if not m:
        return now + FALLBACK
    try:
        zone = ZoneInfo(m["zone"])
        hour = int(m["hour"]) % 12 + (12 if m["ampm"].lower() == "p" else 0)
        minute = int(m["minute"] or 0)
        local = now.astimezone(zone)
        at = local.replace(hour=hour, minute=minute, second=0, microsecond=0)
        if m["month"]:
            month = MONTHS.index(m["month"][:3].lower()) + 1
            at = at.replace(month=month, day=int(m["day"]))
            if at < local - timedelta(days=1):
                at = at.replace(year=at.year + 1)
        elif at < local - timedelta(hours=1):
            at += timedelta(days=1)
        at = max(at, local)
    except (ValueError, KeyError):
        return now + FALLBACK
    if at - local > LONGEST:
        return now + FALLBACK
    return at + MARGIN


def agy_buckets(raw: str) -> list[dict]:
    """Flatten `agy -p /usage --output-format json` quota buckets."""
    try:
        groups = json.loads(raw)["command"]["data"]["groups"]
    except (ValueError, KeyError, TypeError):
        return []
    if not isinstance(groups, list):
        return []
    found = []
    for group in groups:
        if not isinstance(group, dict):
            continue
        for bucket in group.get("buckets") or ():
            if isinstance(bucket, dict) and isinstance(bucket.get("id"), str):
                found.append(bucket)
    return found


def agy_reset_at(usage_raw: str, output_raw: str, now: datetime) -> datetime:
    """Return when Antigravity's exhausted Gemini quota resets, from `/usage` or output."""
    gemini = [b for b in agy_buckets(usage_raw) if b["id"].startswith("gemini-")]
    exhausted = [
        b for b in gemini
        if isinstance(b.get("remaining_fraction"), (int, float))
        and not isinstance(b.get("remaining_fraction"), bool)
        and float(b["remaining_fraction"]) <= 0
    ]
    resets = [
        reset_at(f'reset_time: "{b["reset_time"]}"', now)
        for b in exhausted
        if isinstance(b.get("reset_time"), str) and b["reset_time"]
    ]
    if resets:
        return max(resets)
    return reset_at(output_raw, now)


if __name__ == "__main__":
    now = datetime.now().astimezone()
    print(int(reset_at(sys.stdin.read(), now).timestamp()))
