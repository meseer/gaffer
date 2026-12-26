#!/usr/bin/env python3
"""Tests for modules/providers/limit.py, modules/review/quota.py, and retry.py."""

from __future__ import annotations

import os
import sys
import unittest
from datetime import datetime, timedelta, timezone

ROOT = os.path.join(os.path.dirname(__file__), "..", "..")
sys.path.insert(0, os.path.join(ROOT, "providers"))
sys.path.insert(0, os.path.join(ROOT, "review"))
import limit  # noqa: E402
import quota  # noqa: E402
import retry  # noqa: E402

NOW = datetime(2026, 12, 26, 17, 45, tzinfo=timezone.utc)
RUN = "https://github.com/meseer/fistful-api/actions/runs/55555"


def status(description: str, at: str, url: str = RUN, state: str = "pending") -> dict:
    return {"context": "review", "state": state, "description": description, "created_at": at, "target_url": url}


def run(attempt: int = 1, state: str = "completed") -> dict:
    return {"id": 55555, "status": state, "run_attempt": attempt, "html_url": RUN}


class LimitParsing(unittest.TestCase):
    def test_parses_iso_reset_with_margin(self):
        at = limit.reset_at('reset_time: "2026-12-26T18:30:00Z"', NOW)
        self.assertEqual(at, datetime(2026, 12, 26, 18, 31, tzinfo=timezone.utc))

    def test_parses_wall_clock_reset(self):
        at = limit.reset_at("You've hit your session limit · resets 11:50am (UTC)", NOW)
        self.assertEqual(at.astimezone(timezone.utc), datetime(2026, 12, 27, 11, 51, tzinfo=timezone.utc))
        at2 = limit.reset_at("You've hit your session limit · resets 6:30pm (UTC)", NOW)
        self.assertEqual(at2.astimezone(timezone.utc), datetime(2026, 12, 26, 18, 31, tzinfo=timezone.utc))

    def test_unrecognized_message_falls_back_to_one_hour(self):
        at = limit.reset_at("429 Too Many Requests", NOW)
        self.assertEqual(at, NOW + timedelta(hours=1))


class QuotaAndRetry(unittest.TestCase):
    def test_backoff_and_early_recheck(self):
        now_s = int(NOW.timestamp())
        desc = quota.waiting_status({}, {}, {"antigravity": 0, "codex": now_s + 6 * 3600}, 0, now_s)
        statuses = [status(desc, NOW.isoformat())]
        self.assertEqual(retry.decide(NOW, statuses, run())[0], "wait")

        later = NOW + timedelta(minutes=15)
        self.assertEqual(retry.decide(later, statuses, run())[0], "rerun")
        plan = quota.prepare(statuses, RUN, int(later.timestamp()))
        self.assertEqual(plan["sleeping"], {"codex": now_s + 30 * 60})
        self.assertEqual(plan["quota_count"], 1)

    def test_manual_rerun_clears_sleeping_before_due(self):
        now_s = int(NOW.timestamp())
        desc = quota.waiting_status({}, {}, {"antigravity": 0, "codex": 0}, 0, now_s)
        plan = quota.prepare([status(desc, NOW.isoformat())], RUN, now_s + 60)
        self.assertEqual(plan["sleeping"], {})

    def test_gives_up_at_quota_cap(self):
        now_s = int(NOW.timestamp())
        desc = quota.waiting_status({}, {}, {"antigravity": 0}, quota.MAX_QUOTA_RETRIES, now_s)
        statuses = [status(desc, NOW.isoformat())]
        self.assertEqual(retry.decide(NOW + timedelta(hours=1), statuses, run(quota.MAX_QUOTA_RETRIES + 1))[0], "give-up")

    def test_skips_completed_or_in_progress_runs(self):
        self.assertEqual(retry.decide(NOW, [status("No findings", NOW.isoformat(), state="success")], run())[0], "skip")
        desc = quota.waiting_status({}, {}, {"antigravity": 0}, 0, int(NOW.timestamp()))
        self.assertEqual(
            retry.decide(NOW + timedelta(hours=1), [status(desc, NOW.isoformat())], run(state="in_progress"))[0],
            "skip",
        )


if __name__ == "__main__":
    unittest.main()
