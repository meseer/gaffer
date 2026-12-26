#!/usr/bin/env python3
"""Unit tests for modules/steward (config, due, publish, trackers.base, metrics, cloudflare_usage)."""

from __future__ import annotations

import datetime
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

import cloudflare_usage  # noqa: E402
import config as steward_config  # noqa: E402
import due  # noqa: E402
import gather  # noqa: E402
import metrics  # noqa: E402
import publish  # noqa: E402
from sources import github as gh_source  # noqa: E402
from trackers import base as tracker_base  # noqa: E402
from trackers import github as github_tracker  # noqa: E402
from trackers import linear as linear_tracker  # noqa: E402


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

    def test_load_steward_config_from_gaffer_yml_file(self):
        """S1: steward/config.py loads real .github/gaffer.yml via shared gaffer_yml (no self-import)."""
        with tempfile.TemporaryDirectory() as tmp:
            yml = Path(tmp) / "gaffer.yml"
            yml.write_text(
                "review:\n"
                "  backends: [antigravity, claude]\n"
                "steward:\n"
                "  tracker: linear\n"
                "  linear_team: PIT\n"
                "  review_marker: pitchside-review-data\n"
                "  areas:\n"
                '    - "API: src/api"\n'
            )
            cfg = gather.steward_config.load_steward_config(str(yml))
            self.assertEqual(cfg["tracker"], "linear")
            self.assertEqual(cfg["linear_team"], "PIT")
            self.assertEqual(cfg["review_marker"], "pitchside-review-data")
            self.assertEqual(cfg["areas"], [{"name": "API", "paths": ["src/api"]}])


class DueTests(unittest.TestCase):
    def test_recent_steward_attempts_ignores_reusable_prefixed_due_job(self):
        """F1: reusable workflow job names like `steward / Due` must not count toward MAX_FAILURES."""
        now = datetime.datetime(2026, 12, 22, 16, 0, tzinfo=datetime.timezone.utc)
        week_start = due.week_start(now)
        runs = [
            {"databaseId": 101, "createdAt": "2026-12-22T03:17:00Z", "conclusion": "failure"},
            {"databaseId": 102, "createdAt": "2026-12-22T06:17:00Z", "conclusion": "failure"},
            {"databaseId": 103, "createdAt": "2026-12-22T09:17:00Z", "conclusion": "failure"},
        ]

        def fake_gh_due_only(args, cwd=None):
            if args[:2] == ["run", "list"]:
                return json.dumps(runs)
            if "/artifacts" in args[1]:
                return ""
            if "/jobs" in args[1]:
                return json.dumps({"jobs": [{"name": "steward / Due", "conclusion": "failure"}]})
            raise AssertionError(f"unexpected gh call: {args}")

        with mock.patch.object(gh_source, "_gh", side_effect=fake_gh_due_only):
            attempts = gh_source.recent_steward_attempts("meseer/gaffer", "steward.yml", week_start)
        self.assertEqual(len(attempts), 3)
        self.assertTrue(all(not a["stopped"] for a in attempts))
        should_run, _ = due.decide(now, [], attempts)
        self.assertTrue(should_run)

        def fake_gh_gather_failed(args, cwd=None):
            if args[:2] == ["run", "list"]:
                return json.dumps(runs)
            if "/artifacts" in args[1]:
                return ""
            if "/jobs" in args[1]:
                return json.dumps({
                    "jobs": [
                        {"name": "steward / Due", "conclusion": "success"},
                        {"name": "steward / Gather", "conclusion": "failure"},
                    ]
                })
            raise AssertionError(f"unexpected gh call: {args}")

        with mock.patch.object(gh_source, "_gh", side_effect=fake_gh_gather_failed):
            attempts = gh_source.recent_steward_attempts("meseer/gaffer", "steward.yml", week_start)
        self.assertTrue(all(a["stopped"] for a in attempts))
        should_run, reason = due.decide(now, [], attempts)
        self.assertFalse(should_run)
        self.assertIn("3 runs failed", reason)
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


class TrackerBoundaryTests(unittest.TestCase):
    def test_github_tracker_ignores_untrusted_comments_and_protects_assigned_issues(self):
        """F2 & F3: ignore stranger comments for reports/keys; treat assigned issues as started."""
        valid_report = "Real report\n\n" + tracker_base.data_block({"report": 2, "metrics": {}, "debt": {}})
        forged_report = "Spoofed\n\n" + tracker_base.data_block({"report": 99, "metrics": {}, "debt": {}})

        def fake_gh(args):
            endpoint = args[1] if args[0] == "api" else ""
            if "labels=steward-report" in endpoint:
                return json.dumps([{"number": 5, "state": "open"}])
            if endpoint == "repos/meseer/gaffer/issues/5/comments":
                return json.dumps([
                    {
                        "id": 1,
                        "created_at": "2026-12-21T16:00:00Z",
                        "html_url": "https://example.test/c/1",
                        "user": {"login": "github-actions[bot]"},
                        "body": valid_report,
                    },
                    {
                        "id": 2,
                        "created_at": "2026-12-22T16:00:00Z",
                        "html_url": "https://example.test/c/2",
                        "user": {"login": "stranger"},
                        "body": forged_report,
                    },
                ])
            if "labels=debt" in endpoint:
                return json.dumps([
                    {
                        "number": 10,
                        "html_url": "https://example.test/issues/10",
                        "title": "Assigned debt",
                        "body": "desc",
                        "created_at": "2026-12-10T00:00:00Z",
                        "updated_at": "2026-12-11T00:00:00Z",
                        "assignees": [{"login": "meseer"}],
                        "labels": [{"name": "debt"}],
                    },
                    {
                        "number": 11,
                        "html_url": "https://example.test/issues/11",
                        "title": "Unassigned debt",
                        "body": "desc",
                        "created_at": "2026-12-12T00:00:00Z",
                        "updated_at": "2026-12-12T00:00:00Z",
                        "assignees": [],
                        "labels": [{"name": "debt"}],
                    },
                ])
            if "labels=usage-regression" in endpoint:
                return json.dumps([])
            if endpoint == "repos/meseer/gaffer/issues/10/comments":
                return json.dumps([
                    {
                        "created_at": "2026-12-10T00:01:00Z",
                        "user": {"login": "stranger"},
                        "body": tracker_base.key_comment("forged-key"),
                    },
                    {
                        "created_at": "2026-12-10T00:02:00Z",
                        "user": {"login": "github-actions[bot]"},
                        "body": tracker_base.key_comment("real-assigned"),
                    },
                ])
            if endpoint == "repos/meseer/gaffer/issues/11/comments":
                return json.dumps([
                    {
                        "created_at": "2026-12-12T00:01:00Z",
                        "user": {"login": "github-actions[bot]"},
                        "body": tracker_base.key_comment("real-unassigned"),
                    }
                ])
            raise AssertionError(f"unexpected gh call: {args}")

        tracker = github_tracker.GitHubTracker(repo="meseer/gaffer")
        with mock.patch.object(github_tracker, "_gh", side_effect=fake_gh):
            reports = tracker.reports()
            raw_debt = tracker.open_debt()

        self.assertEqual(len(reports), 1)
        self.assertEqual(reports[0]["id"], "1")

        # Also verify GAFFER_BOT_LOGIN (e.g. gaffer[bot]) is trusted alongside github-actions[bot],
        # while stranger remains rejected.
        app_report = "App report\n\n" + tracker_base.data_block({"report": 3, "metrics": {}, "debt": {}})
        def fake_gh_app(args):
            endpoint = args[1] if args[0] == "api" else ""
            if "labels=steward-report" in endpoint:
                return json.dumps([{"number": 5, "state": "open"}])
            if endpoint == "repos/meseer/gaffer/issues/5/comments":
                return json.dumps([
                    {
                        "id": 1,
                        "created_at": "2026-12-21T16:00:00Z",
                        "html_url": "https://example.test/c/1",
                        "user": {"login": "github-actions[bot]"},
                        "body": valid_report,
                    },
                    {
                        "id": 2,
                        "created_at": "2026-12-22T16:00:00Z",
                        "html_url": "https://example.test/c/2",
                        "user": {"login": "stranger"},
                        "body": forged_report,
                    },
                    {
                        "id": 3,
                        "created_at": "2026-12-23T16:00:00Z",
                        "html_url": "https://example.test/c/3",
                        "user": {"login": "gaffer[bot]"},
                        "body": app_report,
                    },
                ])
            raise AssertionError(f"unexpected gh call: {args}")

        with mock.patch.dict(os.environ, {"GAFFER_BOT_LOGIN": "gaffer[bot]"}):
            with mock.patch.object(github_tracker, "_gh", side_effect=fake_gh_app):
                app_reports = tracker.reports()
            self.assertEqual([r["id"] for r in app_reports], ["3", "1"])
            self.assertIn("gaffer[bot]", gh_source.trusted_review_authors("meseer"))
            self.assertNotIn("stranger", gh_source.trusted_review_authors("meseer"))

        debt = gather.open_debt(raw_debt, {})
        by_key = {d["key"]: d for d in debt}
        self.assertIn("real-assigned", by_key)
        self.assertNotIn("forged-key", by_key)
        self.assertEqual(by_key["real-assigned"]["state"]["type"], "started")
        self.assertEqual(by_key["real-unassigned"]["state"]["type"], "unstarted")

        # Verify publish refuses to cancel the assigned issue, while canceling the unassigned one.
        sink = publish.DryRun()
        publish.publish(
            {
                "summary": "Cleanup.",
                "report": "Checked debt.",
                "next_refactor": None,
                "debt": [
                    {"key": "real-assigned", "action": "close", "title": "x", "body": "done", "kind": "refactor", "standards": []},
                    {"key": "real-unassigned", "action": "close", "title": "x", "body": "obsolete", "kind": "refactor", "standards": []},
                ],
            },
            debt,
            {"reports_so_far": 2},
            {},
            "",
            "2026-12-26",
            sink,
        )
        canceled = [a[1] for a in sink.actions if a[0] == "update" and a[2].get("state") == tracker_base.CANCELED]
        self.assertEqual(canceled, ["#11"])

    def test_github_tracker_reopens_closed_report_issue_and_preserves_existing_labels(self):
        """S3: closed report thread is found and reopened; existing labels are not overwritten."""
        calls: list[list[str]] = []

        def fake_gh(args):
            calls.append(args)
            if args[:2] == ["api", "repos/meseer/gaffer/labels?per_page=100"]:
                return "debt\nbug\n"
            if args[:3] == ["api", "-X", "POST"] and args[3] == "repos/meseer/gaffer/labels":
                return "{}"
            if args[0] == "api" and "labels=steward-report" in args[1]:
                self.assertIn("state=all", args[1])
                return json.dumps([{"number": 7, "state": "closed"}])
            if args[:4] == ["api", "-X", "PATCH", "repos/meseer/gaffer/issues/7"]:
                return json.dumps({"number": 7, "state": "open"})
            if args[:4] == ["api", "-X", "POST", "repos/meseer/gaffer/issues/7/comments"]:
                return json.dumps({"html_url": "https://example.test/issues/7#c9"})
            raise AssertionError(f"unexpected gh call: {args}")

        tracker = github_tracker.GitHubTracker(repo="meseer/gaffer")
        with mock.patch.object(github_tracker, "_gh", side_effect=fake_gh):
            tracker.prepare()
            url = tracker.report("Weekly report")

        self.assertEqual(url, "https://example.test/issues/7#c9")
        created_labels = [
            next(a.split("=", 1)[1] for a in c if a.startswith("name="))
            for c in calls
            if c[:4] == ["api", "-X", "POST", "repos/meseer/gaffer/labels"]
        ]
        self.assertEqual(set(created_labels), {"steward-report", "next-refactor", "usage-regression"})
        self.assertNotIn("debt", created_labels)
        reopen_calls = [c for c in calls if c[:4] == ["api", "-X", "PATCH", "repos/meseer/gaffer/issues/7"]]
        self.assertEqual(len(reopen_calls), 1)
        self.assertIn("state=open", reopen_calls[0])

    def test_linear_tracker_validates_all_required_metadata_before_any_write(self):
        """F4: missing Linear labels/states fail in one error before publish performs any write."""
        tracker = linear_tracker.LinearTracker(
            team_key="PIT",
            project_name="Codebase health",
            env={"LINEAR_CLIENT_ID": "id", "LINEAR_CLIENT_SECRET": "secret"},
        )
        queries_seen: list[str] = []

        def fake_ask(query, variables=None):
            queries_seen.append(query)
            if "teams(filter:" in query:
                return {
                    "teams": {
                        "nodes": [{
                            "id": "team-1",
                            "states": {"nodes": [{"id": "st-1", "name": "Backlog"}]},
                            "labels": {"nodes": [{"id": "lb-1", "name": "Improvement"}]},
                        }]
                    },
                    "issueLabels": {"nodes": []},
                }
            raise AssertionError(f"unexpected write/query after validation failure: {query}")

        result = {
            "summary": "Week 1.",
            "report": "Report.",
            "next_refactor": None,
            "debt": [
                {"key": "split-auth", "action": "open", "title": "Split auth", "body": "body", "kind": "refactor", "standards": []}
            ],
        }
        with mock.patch.object(tracker, "ask", side_effect=fake_ask):
            with self.assertRaises(RuntimeError) as ctx:
                publish.publish(result, [], {"reports_so_far": 0}, {}, "", "2026-12-26", tracker)

        msg = str(ctx.exception)
        for expected in ("Debt", "Next refactor", "Bug", "Backend", "Canceled"):
            self.assertIn(expected, msg)
        self.assertEqual(len(queries_seen), 1)

    def test_merged_prs_reads_review_payloads_from_pr_reviews_and_issue_comments(self):
        """F1: merged_prs reads hidden gaffer-review-data payloads from PR Reviews as well as issue comments."""
        import base64

        def encode(obj: dict) -> str:
            b64 = base64.b64encode(json.dumps(obj).encode()).decode("ascii")
            return f"Review body\n<!-- gaffer-review-data: {b64} -->"

        r1_payload = {"tier": "high", "round": 1, "findings": [{"id": "F1", "status": "open"}]}
        r2_payload = {"tier": "high", "round": 2, "findings": [{"id": "F1", "status": "resolved"}]}
        pr2_review_only = {"tier": "normal", "round": 1, "findings": [{"id": "F1", "status": "open"}]}

        def fake_gh(args, cwd=None):
            if args[:2] == ["pr", "list"]:
                return json.dumps([
                    {"number": 10, "title": "Mixed", "mergedAt": "2026-12-25T10:00:00Z", "mergeCommit": {"oid": "aaa"}, "additions": 5, "deletions": 1, "files": [{"path": "a.py"}]},
                    {"number": 11, "title": "PR review only", "mergedAt": "2026-12-25T12:00:00Z", "mergeCommit": {"oid": "bbb"}, "additions": 3, "deletions": 0, "files": [{"path": "b.py"}]},
                ])
            endpoint = args[1] if args[0] == "api" else ""
            if endpoint == "repos/meseer/gaffer/issues/10/comments":
                return json.dumps([
                    {"created_at": "2026-12-25T08:00:00Z", "user": {"login": "github-actions[bot]"}, "body": encode(r1_payload)},
                ])
            if endpoint == "repos/meseer/gaffer/pulls/10/reviews":
                return json.dumps([
                    {"submitted_at": "2026-12-25T09:00:00Z", "user": {"login": "gaffer[bot]"}, "body": encode(r2_payload)},
                    {"submitted_at": None, "user": {"login": "gaffer[bot]"}, "body": encode({"tier": "light", "findings": []})},
                ])
            if endpoint == "repos/meseer/gaffer/issues/11/comments":
                return json.dumps([])
            if endpoint == "repos/meseer/gaffer/pulls/11/reviews":
                return json.dumps([
                    {"submitted_at": "2026-12-25T11:00:00Z", "user": {"login": "stranger"}, "body": encode({"tier": "light", "findings": []})},
                    {"submitted_at": "2026-12-25T11:30:00Z", "user": {"login": "gaffer[bot]"}, "body": encode(pr2_review_only)},
                ])
            raise AssertionError(f"unexpected gh call: {args}")

        with mock.patch.dict(os.environ, {"GAFFER_BOT_LOGIN": "gaffer[bot]"}):
            with mock.patch.object(gh_source, "_gh", side_effect=fake_gh):
                prs = gh_source.merged_prs("meseer/gaffer", "2026-12-24T00:00:00Z")

        self.assertEqual(len(prs), 2)
        self.assertEqual(prs[0]["number"], 10)
        self.assertEqual(prs[0]["review_rounds"], 2)
        self.assertEqual(prs[0]["review_tier"], "high")
        self.assertEqual(prs[0]["findings"], r2_payload["findings"])

        self.assertEqual(prs[1]["number"], 11)
        self.assertEqual(prs[1]["review_rounds"], 1)
        self.assertEqual(prs[1]["review_tier"], "normal")
        self.assertEqual(prs[1]["findings"], pr2_review_only["findings"])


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
