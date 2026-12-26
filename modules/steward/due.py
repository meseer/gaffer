#!/usr/bin/env python3
"""Whether this tick of the steward's schedule should run it.

    GH_TOKEN=... GH_REPO=owner/repo EVENT=schedule \
        python3 modules/steward/due.py [config.json]
"""

from __future__ import annotations

import json
import os
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import config as steward_config  # noqa: E402
from sources import github as gh_source  # noqa: E402
from trackers import build_tracker  # noqa: E402

LIMIT_ARTIFACT = "usage-limit-"
WEEK_STARTS = (0, 15)  # Monday, 15:00 UTC (08:00 America/Vancouver)
MAX_FAILURES = 3


def week_start(now: datetime) -> datetime:
    day, hour = WEEK_STARTS
    monday = (now - timedelta(days=(now.weekday() - day) % 7)).date()
    start = datetime(monday.year, monday.month, monday.day, hour, tzinfo=timezone.utc)
    return start if start <= now else start - timedelta(days=7)


def when(at: datetime) -> str:
    return at.strftime("%a %d %b %H:%M UTC")


def stamp(iso: str) -> datetime:
    return datetime.fromisoformat(iso.replace("Z", "+00:00"))


def decide(now: datetime, reports: list[str], attempts: list[dict]) -> tuple[bool, str]:
    """Return `(should_run, reason)` for a scheduled steward tick."""
    start = week_start(now)
    if any(stamp(r) >= start for r in reports):
        return False, f"this week's report is out (week from {when(start)})"
    week = [a for a in attempts if stamp(a["created_at"]) >= start]
    resets = [
        int(n[len(LIMIT_ARTIFACT):])
        for a in week
        for n in a["artifacts"]
        if n.startswith(LIMIT_ARTIFACT) and n[len(LIMIT_ARTIFACT):].isdigit()
    ]
    if resets and max(resets) > now.timestamp():
        reset = datetime.fromtimestamp(max(resets), timezone.utc)
        return False, f"the usage limit stopped this week's run; it resets {when(reset)}"
    failed = sum(
        1 for a in week if a["stopped"] and not any(n.startswith(LIMIT_ARTIFACT) for n in a["artifacts"])
    )
    if failed >= MAX_FAILURES:
        return (
            False,
            f"{failed} runs failed this week for reasons other than the usage limit; start one by hand once fixed",
        )
    return True, f"no report yet for the week from {when(start)}"


def main() -> int:
    cfg_path = sys.argv[1] if len(sys.argv) > 1 else ""
    cfg = json.loads(Path(cfg_path).read_text()) if cfg_path and os.path.isfile(cfg_path) else steward_config.load_steward_config()
    event = os.environ.get("EVENT", "schedule")

    if event == "workflow_dispatch":
        run, reason = True, "started by hand"
    else:
        tracker = build_tracker(cfg)
        reports = [r["createdAt"] for r in tracker.reports()]
        now = datetime.now(timezone.utc)
        repo = os.environ.get("GH_REPO") or os.environ["GITHUB_REPOSITORY"]
        workflow = os.environ.get("STEWARD_WORKFLOW", "steward.yml")
        attempts = gh_source.recent_steward_attempts(repo, workflow, week_start(now))
        run, reason = decide(now, reports, attempts)

    print(f"run={str(run).lower()}")
    print(reason, file=sys.stderr)
    for name, line in (
        ("GITHUB_OUTPUT", f"run={str(run).lower()}\n"),
        ("GITHUB_STEP_SUMMARY", f"Steward {'runs' if run else 'skipped'}: {reason}\n"),
    ):
        if os.environ.get(name):
            with open(os.environ[name], "a") as f:
                f.write(line)
    return 0


if __name__ == "__main__":
    sys.exit(main())
