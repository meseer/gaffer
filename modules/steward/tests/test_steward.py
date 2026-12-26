#!/usr/bin/env python3
"""Unit tests for modules/steward (config, due, publish, trackers.base, metrics, cloudflare_usage)."""

from __future__ import annotations

import datetime
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

import cloudflare_usage  # noqa: E402
import config as steward_config  # noqa: E402
import due  # noqa: E402
import metrics  # noqa: E402
import publish  # noqa: E402
from trackers import base as tracker_base  # noqa: E402


class StewardConfigTests(unittest.TestCase):
    def test_defaults_and_auto_tracker(self):
        cfg = steward_config.load_steward_config("")
        self.assertEqual(cfg["tracker"], "auto")
        self.assertEqual(cfg["backend"], "auto")
        self.assertEqual(steward_config.resolve_tracker_mode("auto", {}), "github")
        self.assertEqual(
            steward_config.resolve_tracker_mode("auto", {"LINEAR_CLIENT_ID": "a", "LINEAR_CLIENT_SECRET": "b"}),
            "linear",
        )

    def test_parses_areas_and_rejects_invalid_keys(self):
        cfg = steward_config.validate_steward_section({
            "tracker": "linear",
            "backend": "claude",
            "linear_team": "PIT",
            "areas": ["Core API: src/api, src/db", "docs"],
        })
        self.assertEqual(
            cfg["areas"],
            [{"name": "Core API", "paths": ["src/api", "src/db"]}, {"name": "docs", "paths": ["docs"]}],
        )
        with self.assertRaises(ValueError):
            steward_config.validate_steward_section({"bad_key": "x"})
        with self.assertRaises(ValueError):
            steward_config.validate_steward_section({"tracker": "jira"})
        with self.assertRaises(ValueError):
            steward_config.validate_steward_section({"areas": "src/"})


class DueTests(unittest.TestCase):
    def test_decide_week_boundaries_limits_and_failure_cap(self):
        now = datetime.datetime(2026, 12, 22, 16, 0, tzinfo=datetime.timezone.utc)  # Tue
        run, _ = due.decide(now, [], [])
        self.assertTrue(run)

        # Report already out this week (Mon 15:05 UTC).
        run, _ = due.decide(now, ["2026-12-21T15:05:00Z"], [])
        self.assertFalse(run)

        # Report from previous week (Mon 14:59 UTC) does not suppress this week.
        run, _ = due.decide(now, ["2026-12-21T14:59:00Z"], [])
        self.assertTrue(run)

        # Active usage limit artifact blocks until reset, and does not count toward MAX_FAILURES.
        future_ts = int((now + datetime.timedelta(hours=2)).timestamp())
        limited = [{"created_at": "2026-12-22T12:00:00Z", "artifacts": [f"usage-limit-{future_ts}"], "stopped": True}]
        run, reason = due.decide(now, [], limited * 5)
        self.assertFalse(run)
        self.assertIn("usage limit", reason)

        # Expired usage limit allows retry even if 5 previous attempts were rate-limited.
        past_ts = int((now - datetime.timedelta(minutes=5)).timestamp())
        expired = [{"created_at": "2026-12-22T12:00:00Z", "artifacts": [f"usage-limit-{past_ts}"], "stopped": True}]
        run, _ = due.decide(now, [], expired * 5)
        self.assertTrue(run)

        # 3 non-limit failures stop automatic retries.
        failed = [{"created_at": "2026-12-22T12:00:00Z", "artifacts": [], "stopped": True}]
        run, reason = due.decide(now, [], failed * due.MAX_FAILURES)
        self.assertFalse(run)
        self.assertIn("3 runs failed", reason)


class PublishAndDataBlockTests(unittest.TestCase):
    def test_data_block_round_trip_ignores_quoted_heading_above(self):
        payload = {"report": 3, "metrics": {"source_lines": 100}, "debt": {"foo": "#1"}}
        body = "Quoted +++ Steward data above\n\n" + tracker_base.data_block(payload)
        self.assertEqual(tracker_base.read_data(body), payload)
        self.assertEqual(tracker_base.without_data(body), "Quoted +++ Steward data above\n")
        self.assertEqual(
            tracker_base.filed_key([{"body": tracker_base.key_comment("foo-bar"), "createdAt": "2026-12-01T00:00:00Z"}]),
            "foo-bar",
        )

    def test_publish_enforces_report_only_cap_building_and_usage_rules(self):
        sink = publish.DryRun()
        debt = [
            {
                "key": "in-flight",
                "identifier": "#10",
                "url": "https://example.test/10",
                "kind": "debt",
                "state": {"name": "In Progress", "type": "started"},
                "priority": tracker_base.MEDIUM,
                "labels": {"nodes": [{"name": tracker_base.DEBT}]},
            },
            {
                "key": "old-next",
                "identifier": "#11",
                "url": "https://example.test/11",
                "kind": "debt",
                "state": {"name": "Backlog", "type": "unstarted"},
                "priority": tracker_base.HIGH,
                "labels": {"nodes": [{"name": tracker_base.DEBT}, {"name": tracker_base.NEXT}]},
            },
        ]
        result = {
            "summary": "Steady week.",
            "report": "See {{debt:new-item}} and {{debt:cf-spike}}.",
            "next_refactor": "cf-spike",  # usage issue must NEVER become next_refactor
            "debt": [
                {"key": "Bad_Key", "action": "open", "title": "Bad", "body": "x", "kind": "refactor", "standards": []},
                {"key": "new-item", "action": "open", "title": "Clean auth", "body": "body", "kind": "refactor", "standards": ["SEC-1"]},
                {"key": "cf-spike", "action": "open", "title": "D1 reads", "body": "body", "kind": "usage", "standards": []},
                {"key": "in-flight", "action": "close", "title": "x", "body": "obsolete", "kind": "refactor", "standards": []},
            ],
        }
        summary = publish.publish(
            result,
            debt,
            {"reports_so_far": 3},
            {"source_lines": 500},
            "10 turns",
            "2026-12-26",
            sink,
        )
        self.assertIn("2 debt issues opened", summary)
        self.assertIn("next refactor: none", summary)
        # In-progress issue must NOT be canceled.
        cancels = [a for a in sink.actions if a[0] == "update" and a[1] == "#10" and a[2].get("state") == tracker_base.CANCELED]
        self.assertEqual(cancels, [])
        # Report links substituted and data block appended.
        report_body = [a[1] for a in sink.actions if a[0] == "report"][0]
        self.assertIn("[DRY-1](https://example.test/issues/DRY-1)", report_body)
        self.assertIn("is a usage issue, not a refactor", report_body)
        self.assertEqual(tracker_base.read_data(report_body)["report"], 4)


class CloudflareAndMetricsTests(unittest.TestCase):
    def test_cloudflare_unavailable_without_account_or_token(self):
        self.assertIn("unavailable", cloudflare_usage.collect(account_id="", env={}))
        self.assertIn("unavailable", cloudflare_usage.collect(account_id="acc123", env={}))

    def test_cloudflare_summarise_ratios_and_queries(self):
        span = cloudflare_usage.weeks(datetime.date(2026, 12, 26))
        raw_daily = {
            "workers": [
                {"dimensions": {"date": span["this"][0], "scriptName": "api"}, "sum": {"requests": 1000, "errors": 2}},
                {"dimensions": {"date": span["last"][0], "scriptName": "api"}, "sum": {"requests": 500, "errors": 0}},
            ],
            "d1": [
                {"dimensions": {"date": span["this"][0]}, "sum": {"rowsRead": 5000, "rowsWritten": 100}},
                {"dimensions": {"date": span["last"][0]}, "sum": {"rowsRead": 2500, "rowsWritten": 50}},
            ],
            "queues": [],
            "kv": [],
        }
        out = cloudflare_usage.summarise(raw_daily, [], [], span, api_script="api")
        self.assertEqual(out["ratios"]["this"]["d1_rows_read_per_api_request"], 5.0)
        self.assertEqual(out["ratios"]["last"]["d1_rows_read_per_api_request"], 5.0)

    def test_metrics_and_auto_areas_on_temp_git_repo(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            (root / "src").mkdir()
            (root / "src" / "app.ts").write_text("a\nb\nc\n")
            (root / "test").mkdir()
            (root / "test" / "app.test.ts").write_text("t\n")
            (root / "docs").mkdir()
            (root / "docs" / "design.md").write_text("# Design\n")
            subprocess.run(["git", "add", "."], cwd=root, check=True)

            m = metrics.measure_repo(root, today=datetime.date(2026, 12, 26))
            self.assertEqual(m["source_files"], 1)
            self.assertEqual(m["source_lines"], 3)
            self.assertEqual(m["test_files"], 1)
            self.assertEqual(m["doc_files"], 1)

            areas = metrics.auto_areas(root)
            self.assertEqual([a["name"] for a in areas], ["src", "Tooling, CI and docs"])


if __name__ == "__main__":
    unittest.main()
