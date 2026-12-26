#!/usr/bin/env python3
"""Unit tests for modules/providers/claude_parse.py (local `claude -p --output-format json` parser)."""

from __future__ import annotations

import json
import os
import sys
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "..", "providers"))
import claude_parse  # noqa: E402


class ClaudeParseTests(unittest.TestCase):
    def test_parses_review_success_and_usage(self):
        payload = {
            "type": "result",
            "subtype": "success",
            "is_error": False,
            "num_turns": 6,
            "duration_ms": 42500,
            "total_cost_usd": 0.146,
            "usage": {
                "input_tokens": 1200,
                "cache_creation_input_tokens": 18000,
                "cache_read_input_tokens": 50000,
                "output_tokens": 900,
            },
            "modelUsage": {"claude-opus-4-6": {"costUSD": 0.146}},
            "structured_output": {
                "verdict": "No findings.",
                "findings": [],
                "comment": "No findings.",
            },
        }
        out = claude_parse.parse_claude_output(json.dumps(payload), mode="review", fallback_model="opus")
        self.assertTrue(out["ok"])
        self.assertEqual(out["reason"], "ok")
        self.assertEqual(out["model"], "claude-opus-4-6")
        self.assertEqual(out["usage"], "~$0.15 · 6 turns · 20k uncached · 42s")
        self.assertEqual(out["result"]["verdict"], "No findings.")

    def test_parses_steward_success(self):
        payload = {
            "type": "result",
            "is_error": False,
            "num_turns": 10,
            "duration_ms": 120000,
            "total_cost_usd": 0.5,
            "usage": {"input_tokens": 5000, "output_tokens": 2000},
            "structured_output": {"summary": "Healthy.", "report": "All good.", "debt": []},
        }
        out = claude_parse.parse_claude_output(json.dumps(payload), mode="steward", fallback_model="opus")
        self.assertTrue(out["ok"])
        self.assertEqual(out["model"], "opus")
        self.assertEqual(out["result"]["summary"], "Healthy.")

    def test_detects_quota_limit_with_reset_timestamp(self):
        payload = {
            "type": "result",
            "is_error": True,
            "result": "You've hit your limit · resets 2026-12-27T05:00:00Z",
        }
        out = claude_parse.parse_claude_output(json.dumps(payload), mode="review")
        self.assertFalse(out["ok"])
        self.assertEqual(out["reason"], "quota limit")
        self.assertTrue(out["limited_until"].isdigit())
        self.assertGreater(int(out["limited_until"]), 0)

    def test_non_error_result_mentioning_rate_limit_is_not_quota_limit(self):
        """F2: non-error prose mentioning 'rate limit' (e.g. out of turns) must not be classified as quota limit."""
        payload = {
            "type": "result",
            "subtype": "error_max_turns",
            "is_error": False,
            "num_turns": 50,
            "result": "The PR adds a rate limit of 300 saves a day. I ran out of turns before finishing.",
        }
        out = claude_parse.parse_claude_output(json.dumps(payload), mode="review")
        self.assertFalse(out["ok"])
        self.assertEqual(out["reason"], "failed")
        self.assertEqual(out["limited_until"], "")

    def test_detects_not_logged_in_from_stderr_or_result(self):
        out = claude_parse.parse_claude_output("", mode="review", stderr_text="Not logged in · Please run /login")
        self.assertFalse(out["ok"])
        self.assertEqual(out["reason"], "not logged in")
        self.assertEqual(out["limited_until"], "")

    def test_rejects_missing_or_wrong_structured_output(self):
        payload = {
            "type": "result",
            "is_error": False,
            "structured_output": {"only_verdict": "missing fields"},
        }
        out = claude_parse.parse_claude_output(json.dumps(payload), mode="review")
        self.assertFalse(out["ok"])
        self.assertEqual(out["reason"], "failed")


if __name__ == "__main__":
    unittest.main()
