#!/usr/bin/env python3
"""Unit tests for modules/dependabot/merge.py."""

from __future__ import annotations

import contextlib
import io
import json
import os
import subprocess
import sys
import unittest
from unittest import mock

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))
import merge  # noqa: E402

GROUPED = """Bumps the actions group with 2 updates: [gradle/actions/setup-gradle](https://github.com/gradle/actions) and [pnpm/action-setup](https://github.com/pnpm/action-setup).


Updates `gradle/actions/setup-gradle` from 5.0.2 to 6.4.1
- [Release notes](https://github.com/gradle/actions/releases)

Updates `pnpm/action-setup` from 6.0.10 to 6.1.0
- [Release notes](https://github.com/pnpm/action-setup/releases)

---
updated-dependencies:
- dependency-name: gradle/actions/setup-gradle
  dependency-version: 6.4.1
  update-type: version-update:semver-major
  dependency-group: actions
- dependency-name: pnpm/action-setup
  dependency-version: 6.1.0
  update-type: version-update:semver-minor
  dependency-group: actions
...

Signed-off-by: dependabot[bot] <support@github.com>"""

SECURITY = """Bumps [source-map-js](https://github.com/7rulnik/source-map-js) from 1.2.1 to 1.2.2.
- [Commits](https://github.com/7rulnik/source-map-js/compare/v1.2.1...v1.2.2)

---
updated-dependencies:
- dependency-name: source-map-js
  dependency-version: 1.2.2
  dependency-type: indirect
  dependency-group: backend-security
...

Signed-off-by: dependabot[bot] <support@github.com>"""

SECURITY_MAJOR = SECURITY.replace("1.2.1 to 1.2.2", "1.2.1 to 2.0.0")
ZERO_MINOR = SECURITY.replace("1.2.1 to 1.2.2", "0.3.1 to 0.4.0")
ZERO_PATCH = SECURITY.replace("1.2.1 to 1.2.2", "0.3.1 to 0.3.2")
MINOR_ONLY = GROUPED.replace("semver-major", "semver-minor").replace("5.0.2 to 6.4.1", "5.0.2 to 5.1.0")

SYNC_RULES = merge.parse_extra_rules(
    json.dumps([
        {
            "branch": "seed-sync/team-names",
            "pr_author": "meseer",
            "commit_author": "github-actions[bot]",
            "allowed_files": [
                "backend/migrations/seed_team_names.sql",
                "backend/migrations/seed_venue_overrides.sql",
            ],
            "body": "Merged by Dependabot merge workflow for team-name sync.",
        }
    ])
)


def check(name: str, conclusion: str | None = "SUCCESS", status: str = "COMPLETED", workflow: str = "CI"):
    return {
        "__typename": "CheckRun",
        "name": name,
        "workflowName": workflow,
        "status": status,
        "conclusion": conclusion,
    }


def review(state: str = "SUCCESS", context: str = "review"):
    return {"__typename": "StatusContext", "context": context, "state": state}


def pr(**overrides):
    base = {
        "number": 1,
        "title": "Bump x",
        "state": "OPEN",
        "isDraft": False,
        "isCrossRepository": False,
        "baseRefName": "main",
        "headRefName": "dependabot/npm_and_yarn/source-map-js-1.2.2",
        "author": {"login": "app/dependabot"},
        "headRefOid": "abc1234def",
        "mergeable": "MERGEABLE",
        "commits": [
            {
                "oid": "abc1234def",
                "messageBody": SECURITY,
                "authors": [{"login": "dependabot[bot]"}],
            }
        ],
        "statusCheckRollup": [check("build"), check("badges", "SKIPPED"), review()],
    }
    base.update(overrides)
    return base


class BumpTest(unittest.TestCase):
    def test_a_major_in_a_group_holds_the_group(self):
        self.assertIn("major", merge.bump_problem([GROUPED]) or "")

    def test_minor_and_patch_pass(self):
        self.assertIsNone(merge.bump_problem([MINOR_ONLY]))

    def test_a_security_patch_without_update_type_passes(self):
        self.assertIsNone(merge.bump_problem([SECURITY]))

    def test_a_security_major_without_update_type_holds(self):
        self.assertIn("2.0.0", merge.bump_problem([SECURITY_MAJOR]) or "")

    def test_zero_minor_auto_merges_by_default_and_holds_when_disabled(self):
        # Default: 0.x minor bumps auto-merge once review and all checks pass.
        self.assertIsNone(merge.bump_problem([ZERO_MINOR]))
        self.assertIsNone(merge.bump_problem([ZERO_PATCH]))
        # 0.x -> 1.0.0 is still a major bump and always held.
        zero_to_one = SECURITY.replace("1.2.1 to 1.2.2", "0.9.1 to 1.0.0")
        self.assertIn("1.0.0", merge.bump_problem([zero_to_one]) or "")
        # Opt-out: allow_zero_minor=False holds 0.x minor bumps while allowing 0.x patches.
        self.assertIn("0.4.0", merge.bump_problem([ZERO_MINOR], allow_zero_minor=False) or "")
        self.assertIsNone(merge.bump_problem([ZERO_PATCH], allow_zero_minor=False))

    def test_a_message_with_no_versions_is_not_trusted(self):
        self.assertIsNotNone(merge.bump_problem(["Bump something\n\nSigned-off-by: x"]))

    def test_bare_majors_as_actions_write_them(self):
        self.assertIsNotNone(merge.bump_problem(["Updates `actions/checkout` from 4 to 7\n"]))

    def test_subdirectory_suffix_passes(self):
        self.assertIsNone(merge.bump_problem(["Bumps [foo](https://example.test) from 1.2.1 to 1.2.2 in /backend.\n"]))

    def test_unreadable_version_beside_readable_one_holds(self):
        mixed_label = "Updates `a` from 1.0.0 to 1.1.0\nUpdates `b` from release-3 to release-4\n"
        self.assertIn("could not read", merge.bump_problem([mixed_label]) or "")

        mixed_caret = "Updates `a` from 1.0.0 to 1.1.0\nUpdates `b` from ^1.0 to ^2.0\n"
        self.assertIn("could not read", merge.bump_problem([mixed_caret]) or "")

    def test_commit_hashes_are_rejected(self):
        sha_short = "Updates `actions/checkout` from 3d3c42e to 3f5c822\n"
        self.assertIn("could not read", merge.bump_problem([sha_short]) or "")

        sha_full = (
            "Bumps [actions/checkout](https://github.com/actions/checkout) from "
            "3d3c42e5aac5ba805825da76410c181273ba90b1 to 3f5c8225aac5ba805825da76410c181273ba90b2.\n"
        )
        self.assertIn("could not read", merge.bump_problem([sha_full]) or "")

    def test_update_line_without_from_to_holds(self):
        self.assertIn("could not read", merge.bump_problem(["Updates `foo` to 2.0.0\n"]) or "")


class VerdictTest(unittest.TestCase):
    def test_ready(self):
        self.assertIsNone(merge.verdict(pr()))

    def test_review_pending_or_missing_waits(self):
        self.assertIn("pending", merge.verdict(pr(statusCheckRollup=[check("build"), review("PENDING")])) or "")
        self.assertIn("no review", merge.verdict(pr(statusCheckRollup=[check("build")])) or "")

    def test_disable_review_context_still_requires_checks(self):
        self.assertIsNone(merge.verdict(pr(statusCheckRollup=[check("build")]), status_context=""))
        self.assertIn("no checks", merge.verdict(pr(statusCheckRollup=[]), status_context="") or "")

    def test_running_or_failed_check_waits(self):
        running = [check("build", None, "IN_PROGRESS"), review()]
        self.assertIn("not finished", merge.verdict(pr(statusCheckRollup=running)) or "")
        failed = [check("build", "FAILURE"), review()]
        self.assertIn("failure", merge.verdict(pr(statusCheckRollup=failed)) or "")

    def test_a_persons_commit_hands_it_to_them(self):
        commits = pr()["commits"] + [
            {"oid": "fff0000aaa", "messageBody": "Fix the build", "authors": [{"login": "meseer"}]}
        ]
        self.assertIn("fff0000", merge.verdict(pr(commits=commits)) or "")

    def test_empty_commits_waits(self):
        self.assertIn("no commits", merge.verdict(pr(commits=[])) or "")

    def test_not_dependabots_pr(self):
        self.assertIsNotNone(merge.verdict(pr(author={"login": "meseer"})))

    def test_draft_closed_conflicting_fork_and_wrong_base(self):
        self.assertIsNotNone(merge.verdict(pr(isDraft=True)))
        self.assertIsNotNone(merge.verdict(pr(state="CLOSED")))
        self.assertIsNotNone(merge.verdict(pr(mergeable="CONFLICTING")))
        self.assertIn("fork", merge.verdict(pr(isCrossRepository=True)) or "")
        self.assertIn("fork", merge.verdict(pr(isCrossRepository=None)) or "")
        self.assertIn("targets", merge.verdict(pr(baseRefName="develop")) or "")


class ExtraRuleTest(unittest.TestCase):
    def sync_pr(self, **overrides):
        base = pr(
            title="Sync team names",
            author={"login": "meseer"},
            headRefName="seed-sync/team-names",
            commits=[{"oid": "abc1234def", "messageBody": "", "authors": [{"login": "github-actions[bot]"}]}],
            files=[{"path": "backend/migrations/seed_team_names.sql"}],
        )
        base.update(overrides)
        return base

    def test_ready(self):
        self.assertIsNone(merge.verdict(self.sync_pr(), extra_rules=SYNC_RULES))

    def test_fork_or_wrong_pr_author_holds_extra_rule(self):
        self.assertIn("fork", merge.verdict(self.sync_pr(isCrossRepository=True), extra_rules=SYNC_RULES) or "")
        self.assertIn(
            "PR author",
            merge.verdict(self.sync_pr(author={"login": "stranger"}), extra_rules=SYNC_RULES) or "",
        )

    def test_human_commit_or_extra_file_holds(self):
        commits = self.sync_pr()["commits"] + [
            {"oid": "fff0000aaa", "messageBody": "Edit", "authors": [{"login": "meseer"}]}
        ]
        self.assertIn("fff0000", merge.verdict(self.sync_pr(commits=commits), extra_rules=SYNC_RULES) or "")
        files = self.sync_pr()["files"] + [{"path": ".github/workflows/team-name-sync.yml"}]
        self.assertIn("team-name-sync.yml", merge.verdict(self.sync_pr(files=files), extra_rules=SYNC_RULES) or "")
        self.assertIn("nothing", merge.verdict(self.sync_pr(files=[]), extra_rules=SYNC_RULES) or "")

    def test_invalid_extra_rules_fail_closed(self):
        for bad in (
            "not-json",
            "{}",
            '[{"branch":"main","commit_author":"bot","allowed_files":["a"]}]',
            '[{"branch":"x","commit_author":"bot","allowed_files":[]}]',
            '[{"branch":"x","commit_author":"","allowed_files":["a"]}]',
        ):
            with self.assertRaises(ValueError, msg=bad):
                merge.parse_extra_rules(bad, base_branch="main")

    def test_custom_body(self):
        self.assertIn("team-name sync", merge.merge_body(self.sync_pr(), extra_rules=SYNC_RULES))


class MainTest(unittest.TestCase):
    def test_no_merge_token_fails_before_merging_anything(self):
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("MERGE_TOKEN", None)
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                self.assertEqual(merge.main(["1"]), 1)
            self.assertIn("MERGE_TOKEN is empty", out.getvalue())

    def test_unreadable_pr_is_named_and_next_still_checked(self):
        def fake_gh(*args, token=None):
            if args[2] == "1":
                raise subprocess.CalledProcessError(1, "gh", stderr="GraphQL: refused\n")
            return json.dumps(pr())

        out = io.StringIO()
        with mock.patch.object(merge, "gh", fake_gh), contextlib.redirect_stdout(out):
            self.assertEqual(merge.main(["--dry-run", "1", "2"]), 1)
        self.assertIn("::error::#1 could not be read: GraphQL: refused", out.getvalue())
        self.assertIn("would merge", out.getvalue())

    def test_body_lists_each_bump_once(self):
        body = merge.merge_body(pr(commits=[{"oid": "a", "messageBody": MINOR_ONLY, "authors": []}]))
        self.assertIn("- gradle/actions/setup-gradle 5.0.2 to 5.1.0", body)
        self.assertIn("- pnpm/action-setup 6.0.10 to 6.1.0", body)
        self.assertNotIn("Signed-off-by", body)
        self.assertNotIn("the actions group", body)

    def test_resolve_allow_zero_minor_precedence_and_gaffer_yml(self):
        import base64

        self.assertTrue(merge.resolve_allow_zero_minor("true", repo="meseer/demo"))
        self.assertFalse(merge.resolve_allow_zero_minor("false", repo="meseer/demo"))
        with self.assertRaises(ValueError):
            merge.resolve_allow_zero_minor("maybe", repo="meseer/demo")

        # F4 / SEC-2: reads .github/gaffer.yml from the repository's default branch (no ?ref=).
        encoded_false = base64.b64encode(b"dependabot:\n  zero_minor_auto_merge: false\n").decode()
        with mock.patch.object(merge, "gh", return_value=encoded_false) as mocked_gh:
            self.assertFalse(merge.resolve_allow_zero_minor("", repo="meseer/demo"))
            mocked_gh.assert_called_once_with("api", "repos/meseer/demo/contents/.github/gaffer.yml", "--jq", ".content")

        # Missing .github/gaffer.yml (404) defaults to True.
        not_found = subprocess.CalledProcessError(1, "gh", stderr="gh: Not Found (HTTP 404)")
        with mock.patch.object(merge, "gh", side_effect=not_found):
            self.assertTrue(merge.resolve_allow_zero_minor("", repo="meseer/demo"))

        # Non-404 API error fails closed.
        api_err = subprocess.CalledProcessError(1, "gh", stderr="gh: Internal Server Error (HTTP 500)")
        with mock.patch.object(merge, "gh", side_effect=api_err):
            with self.assertRaises(RuntimeError):
                merge.resolve_allow_zero_minor("", repo="meseer/demo")

    def test_main_honors_allow_zero_minor_false(self):
        zero_pr = pr(
            commits=[{"oid": "abc1234def", "messageBody": ZERO_MINOR, "authors": [{"login": "dependabot[bot]"}]}]
        )
        out = io.StringIO()
        with mock.patch.object(merge, "gh", return_value=json.dumps(zero_pr)), contextlib.redirect_stdout(out):
            self.assertEqual(merge.main(["--dry-run", "--allow-zero-minor", "false", "1"]), 0)
        self.assertIn("waits: it holds a major version bump (0.3.1 to 0.4.0)", out.getvalue())

        out = io.StringIO()
        with mock.patch.object(merge, "gh", return_value=json.dumps(zero_pr)), contextlib.redirect_stdout(out):
            self.assertEqual(merge.main(["--dry-run", "--allow-zero-minor", "true", "1"]), 0)
        self.assertIn("#1 would merge", out.getvalue())


if __name__ == "__main__":
    unittest.main()
