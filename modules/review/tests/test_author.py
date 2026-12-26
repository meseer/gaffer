#!/usr/bin/env python3
"""Tests for modules/providers/author.py."""

import os
import sys
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "..", "providers"))
import author  # noqa: E402


def commit(message: str, name: str = "Mykhailo", email: str = "me@example.com", login: str = "meseer") -> dict:
    return {"author": {"login": login}, "commit": {"message": message, "author": {"name": name, "email": email}}}


class DetectProvider(unittest.TestCase):
    def test_detects_claude_from_co_authored_by_trailer(self):
        commits = [commit("Add feature\n\nCo-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>")]
        self.assertEqual(author.detect_provider(commits), "claude")

    def test_detects_codex_from_trailer_or_author(self):
        commits = [commit("Fix bug\n\nCo-Authored-By: Codex <noreply@openai.com>")]
        self.assertEqual(author.detect_provider(commits), "codex")

    def test_detects_antigravity_from_trailer(self):
        commits = [commit("Refactor\n\nCo-Authored-By: Antigravity <noreply@google.com>")]
        self.assertEqual(author.detect_provider(commits), "antigravity")

    def test_human_commit_returns_empty(self):
        commits = [commit("Update README\n\nJust a manual doc tweak")]
        self.assertEqual(author.detect_provider(commits), "")

    def test_human_followup_commit_still_finds_earlier_agent_commit(self):
        commits = [
            commit("Build feature\n\nCo-Authored-By: Claude <noreply@anthropic.com>"),
            commit("Fix typo"),
        ]
        self.assertEqual(author.detect_provider(commits), "claude")

    def test_mentions_in_commit_body_without_trailer_do_not_trigger(self):
        commits = [commit("Document how Claude and Codex are reviewed in docs/review.md")]
        self.assertEqual(author.detect_provider(commits), "")


class PlanBackends(unittest.TestCase):
    def test_excludes_author_provider_when_other_backends_exist(self):
        order = author.plan_backends(["antigravity", "codex", "claude"], author_provider="claude", exclude_author=True)
        self.assertEqual(order, ["antigravity", "codex"])

    def test_excludes_antigravity_when_antigravity_authored(self):
        order = author.plan_backends(["antigravity", "codex", "claude"], author_provider="antigravity", exclude_author=True)
        self.assertEqual(order, ["codex", "claude"])

    def test_keeps_only_backend_if_excluding_would_leave_none(self):
        order = author.plan_backends(["claude"], author_provider="claude", exclude_author=True)
        self.assertEqual(order, ["claude"])

    def test_explicit_override_wins(self):
        order = author.plan_backends(["antigravity", "codex"], author_provider="claude", exclude_author=True, override="claude")
        self.assertEqual(order, ["claude"])

    def test_unknown_override_raises(self):
        with self.assertRaises(ValueError):
            author.plan_backends(["antigravity"], override="unknown")


if __name__ == "__main__":
    unittest.main()
