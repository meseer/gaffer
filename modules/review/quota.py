#!/usr/bin/env python3
"""Provider cooldowns for one Review run, carried in its commit status."""

from __future__ import annotations

import json
import os
import re
import sys
from datetime import datetime, timezone

PROVIDERS = ("antigravity", "codex", "claude")
CLOUD = "Review in progress in Claude Cloud"
WAITING = re.compile(r"^Waiting for usage limits until (\d{4}-\d\d-\d\dT\d\d:\d\dZ)")
# GitHub permits 50 reruns of one workflow. Leave room for ordinary retries.
MAX_QUOTA_RETRIES = 46
BACKOFF_MINUTES = (15, 30, 60, 120, 240)


def retry_count(description: str) -> int:
    match = re.search(r"\bq=(\d+)!?$", description)
    return int(match[1]) if match else 0


def cooldowns(description: str) -> dict[str, tuple[int, int]]:
    if not WAITING.match(description) and not description.startswith(CLOUD):
        return {}
    return {
        provider: (int(until), int(failures))
        for provider, until, failures in re.findall(r"\b(antigravity|codex|claude)=(\d+)/(\d+)", description)
    }


def linked_run(reviews: list[dict]) -> str:
    return next(
        (s["target_url"] for s in reviews if "/actions/runs/" in (s.get("target_url") or "")),
        "",
    )


def prepare(reviews: list[dict], run_url: str, now: int) -> dict:
    """On a rerun, keep sleeping providers from the same round out of the jobs."""
    plan = {"sleeping": {}, "prior": {}, "quota_count": 0, "cloud_disabled": False}
    if not reviews or reviews[0]["state"] != "pending" or linked_run(reviews) != run_url:
        return plan
    description = reviews[0].get("description") or ""
    times = cooldowns(description)
    sleeping = {provider: until for provider, (until, _) in times.items() if until > now}
    is_quota_retry = bool(WAITING.match(description) and times)
    # A manual rerun before any provider is due tries them all.
    if is_quota_retry and sleeping.keys() == times.keys():
        sleeping = {}
    return {
        "sleeping": sleeping,
        "prior": times,
        "quota_count": retry_count(description) + is_quota_retry,
        "cloud_disabled": description.endswith("!"),
    }


def quota_status(times: dict[str, tuple[int, int]], count: int, cloud_disabled: bool = False) -> str:
    due = min(until for until, _ in times.values())
    when = datetime.fromtimestamp((due + 59) // 60 * 60, timezone.utc).strftime("%Y-%m-%dT%H:%MZ")
    next_provider = next(provider for provider in PROVIDERS if provider in times and times[provider][0] == due)
    details = " ".join(
        f"{provider}={times[provider][0]}/{times[provider][1]}"
        for provider in PROVIDERS
        if provider in times
    )
    marker = "!" if cloud_disabled else ""
    return f"Waiting for usage limits until {when} ({next_provider}) {details} q={count}{marker}"


def waiting_status(
    sleeping: dict[str, int],
    prior: dict[str, list[int] | tuple[int, int]],
    limits: dict[str, int],
    count: int,
    now: int,
    cloud_disabled: bool = False,
) -> str:
    """Recheck each provider after its own backoff, or at its reset if sooner."""
    times: dict[str, tuple[int, int]] = {
        provider: (int(prior[provider][0]), int(prior[provider][1]))
        for provider in sleeping
        if provider in prior
    }
    for provider, reset in limits.items():
        failures = min(int(prior.get(provider, (0, 0))[1]) + 1, len(BACKOFF_MINUTES))
        backoff = BACKOFF_MINUTES[failures - 1] * 60
        if reset > now:
            until = min(reset, now + max(backoff, 30 * 60))
        else:
            until = now + backoff
        times[provider] = (until, failures)
    return quota_status(times, count, cloud_disabled)


def restore_cloud(reviews: list[dict]) -> dict:
    """Resume provider rechecks after Cloud fails or uses up its retry budget."""
    if not reviews or reviews[0]["state"] != "pending":
        return {}
    description = reviews[0].get("description") or ""
    times = cooldowns(description)
    count = retry_count(description)
    run = linked_run(reviews)
    if description.startswith(CLOUD) and times and run and count < MAX_QUOTA_RETRIES:
        return {"description": quota_status(times, count, cloud_disabled=True), "target_url": run}
    return {}


def main() -> int:
    operation = sys.argv[1]
    status_context = os.environ.get("STATUS_CONTEXT", "review")
    now = int(datetime.now(timezone.utc).timestamp())
    if operation in ("prepare", "restore"):
        reviews = [status for status in json.load(sys.stdin) if status["context"] == status_context]
        if operation == "prepare":
            for key, value in prepare(reviews, os.environ["REVIEW_RUN_URL"], now).items():
                print(f"{key}={json.dumps(value, separators=(',', ':'))}")
        else:
            print(json.dumps(restore_cloud(reviews)))
    else:
        sleeping = json.loads(os.environ.get("SLEEPING") or "{}")
        prior = json.loads(os.environ.get("PRIOR") or "{}")
        limits = {
            provider: int(os.environ[provider.upper()])
            for provider in PROVIDERS
            if os.environ.get(provider.upper())
        }
        print(
            waiting_status(
                sleeping,
                prior,
                limits,
                int(os.environ.get("QUOTA_COUNT") or "0"),
                now,
                os.environ.get("CLOUD_DISABLED") == "true",
            )
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())
