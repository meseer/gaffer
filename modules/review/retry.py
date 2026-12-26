#!/usr/bin/env python3
"""Re-run a review round left pending by provider usage limits (or stalled Cloud session).

    GH_TOKEN=... GH_REPO=owner/repo python3 modules/review/retry.py
"""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from quota import CLOUD, MAX_QUOTA_RETRIES, WAITING, cooldowns, restore_cloud, retry_count  # noqa: E402

CLOUD_QUIET = timedelta(hours=1)
MAX_RETRIES = 3
MAX_RUN_ATTEMPTS = 50
LIST_WAITS = (5, 10)
RUN_URL = re.compile(r"/actions/runs/(\d+)")
GAVE_UP = "Review stopped after {n} retries; re-run it by hand"
QUOTA_GAVE_UP = "Review stopped after {n} quota rechecks; re-run it by hand"


def stamp(iso: str) -> datetime:
    return datetime.fromisoformat(iso.replace("Z", "+00:00"))


def run_id(statuses: list[dict]) -> int | None:
    for status in statuses:
        match = RUN_URL.search(status.get("target_url") or "")
        if match:
            return int(match.group(1))
    return None


def decide(now: datetime, statuses: list[dict], run: dict | None) -> tuple[str, str]:
    if not statuses or statuses[0]["state"] != "pending":
        return "skip", "review is not pending"
    newest = statuses[0]
    description = newest.get("description") or ""
    waiting = WAITING.match(description)
    providers = cooldowns(description) if waiting else {}
    if providers:
        due = datetime.fromtimestamp(min(until for until, _ in providers.values()), timezone.utc)
        why = "reviewer quota recheck due at " + due.isoformat()
    elif waiting:
        due = stamp(waiting.group(1))
        why = f"usage limits reset at {waiting.group(1)}"
    elif description.startswith(CLOUD):
        due = stamp(newest["created_at"]) + CLOUD_QUIET
        why = f"Claude Cloud has said nothing since {newest['created_at']}"
    else:
        return "skip", "a round is running in Actions"
    if not run:
        return "skip", "no workflow run to re-run"
    if run.get("status") != "completed":
        return "skip", f"run {run['id']} is {run.get('status')}"
    count = retry_count(description)
    attempt = run.get("run_attempt") or 1
    spent = attempt >= MAX_RUN_ATTEMPTS or (
        count >= MAX_QUOTA_RETRIES if providers else attempt - count > MAX_RETRIES
    )
    if spent and waiting:
        return "give-up", why
    if now < due:
        return "wait", why
    if spent and attempt < MAX_RUN_ATTEMPTS and restore_cloud(statuses):
        return "restore-quota", why
    return ("give-up" if spent else "rerun"), why


def gh(*args: str) -> str:
    return subprocess.run(["gh", *args], capture_output=True, text=True, timeout=60, check=True).stdout


def api(path: str):
    return json.loads(gh("api", path))


def reason(error: Exception):
    return getattr(error, "stderr", "") or error


def open_prs(repo: str) -> list[dict]:
    path = f"repos/{repo}/pulls?state=open&per_page=100"
    for wait in LIST_WAITS:
        try:
            return api(path)
        except (subprocess.SubprocessError, ValueError) as e:
            print(f"could not list the open PRs, trying again in {wait}s: {reason(e)}", file=sys.stderr)
            time.sleep(wait)
    return api(path)


def act(repo: str, pr: dict, now: datetime, status_context: str = "review") -> None:
    number, head = pr["number"], pr["head"]["sha"]
    statuses = [
        s for s in api(f"repos/{repo}/commits/{head}/statuses?per_page=100")
        if s["context"] == status_context
    ]
    rid = run_id(statuses)
    run = None
    if statuses and statuses[0]["state"] == "pending" and rid:
        run = api(f"repos/{repo}/actions/runs/{rid}")
    verb, why = decide(now, statuses, run)
    if verb == "skip":
        return
    if verb == "wait":
        print(f"#{number}: waiting, {why}")
    elif verb == "rerun":
        gh("api", "-X", "POST", f"repos/{repo}/actions/runs/{rid}/rerun")
        print(f"#{number}: re-ran run {rid} (attempt {(run.get('run_attempt') or 1) + 1}), {why}")
    elif verb == "restore-quota":
        restored = restore_cloud(statuses)
        gh(
            "api", f"repos/{repo}/statuses/{head}",
            "-f", "state=pending", "-f", f"context={status_context}",
            "-f", f"description={restored['description']}", "-f", f"target_url={restored['target_url']}",
        )
        print(f"#{number}: resumed provider quota checks after Claude Cloud stopped responding")
        if decide(now, [{"state": "pending", **restored}], run)[0] == "rerun":
            gh("api", "-X", "POST", f"repos/{repo}/actions/runs/{rid}/rerun")
    else:
        current = statuses[0]["description"]
        if WAITING.match(current) and cooldowns(current):
            description = QUOTA_GAVE_UP.format(n=MAX_QUOTA_RETRIES)
        else:
            description = GAVE_UP.format(n=MAX_RETRIES)
        gh(
            "api", f"repos/{repo}/statuses/{head}",
            "-f", "state=error", "-f", f"context={status_context}",
            "-f", f"description={description}", "-f", f"target_url={run['html_url']}",
        )
        print(f"#{number}: {description}: {why}")


def main() -> int:
    repo = os.environ["GH_REPO"]
    status_context = os.environ.get("STATUS_CONTEXT", "review")
    now = datetime.now(timezone.utc)
    failed = 0
    try:
        prs = open_prs(repo)
    except (subprocess.SubprocessError, ValueError) as e:
        print(f"could not list the open PRs: {reason(e)}", file=sys.stderr)
        return 1
    for pr in prs:
        try:
            act(repo, pr, now, status_context=status_context)
        except (subprocess.SubprocessError, ValueError, KeyError) as e:
            print(f"#{pr['number']}: could not check: {reason(e)}", file=sys.stderr)
            failed += 1
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
