#!/usr/bin/env python3
"""Unit tests for modules/review/render.py."""

from __future__ import annotations

import os
import sys
import unittest

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))
import render  # noqa: E402

SAMPLE_DIFF = """\
diff --git a/src/uploader.ts b/src/uploader.ts
index 1111111..2222222 100644
--- a/src/uploader.ts
+++ b/src/uploader.ts
@@ -30,4 +30,7 @@ export function handle() {
   const a = 1;
-  const old = true;
+  const b = 2;
+  const c = 3;
+  const d = 4;
   return a;
 }
"""


class RenderTest(unittest.TestCase):
    def test_diff_hunk_parser_and_inline_validation(self):
        hunks = render.parse_diff_right_hunks(SAMPLE_DIFF)
        self.assertIn("src/uploader.ts", hunks)
        # Context line 30, added lines 31, 32, 33, context line 34, 35.
        self.assertEqual(render.can_inline(hunks, "src/uploader.ts", 32, 31), (True, 31))
        self.assertEqual(render.can_inline(hunks, "./src/uploader.ts", 32, None), (True, None))
        # Outside hunk -> cannot inline.
        self.assertEqual(render.can_inline(hunks, "src/uploader.ts", 99, None), (False, None))
        # start_line outside hunk -> inline on line only (drop invalid start_line).
        self.assertEqual(render.can_inline(hunks, "src/uploader.ts", 32, 5), (True, None))

    def test_structured_review_splits_inline_and_body_findings(self):
        result = {
            "verdict": "1 open issue and 1 suggestion.",
            "compatibility": "No breaking changes to existing API callers.",
            "findings": [
                {
                    "id": "F1",
                    "label": "issue",
                    "standard": "NONE",
                    "title": "Missing rate limit",
                    "status": "open",
                    "file": "src/uploader.ts",
                    "line": 32,
                    "start_line": 31,
                    "what_happens": "A caller can spam writes.",
                    "why": "Exhausts free D1 daily write quota.",
                    "fix": "Add per-user rate limit.",
                },
                {
                    "id": "F2",
                    "label": "suggestion",
                    "standard": "NONE",
                    "title": "Outside diff note",
                    "status": "open",
                    "file": "src/other.ts",
                    "line": 10,
                    "what_happens": "Other file is untouched.",
                    "why": "Keep tidy.",
                    "fix": "Optional cleanup.",
                },
            ],
            "comment": "",
        }
        payload, fallback = render.render_review(
            result,
            diff_text=SAMPLE_DIFF,
            repo="meseer/fistful-api",
            head="a" * 40,
            footer="<sub>Round 1</sub>",
            marker="gaffer-review",
            data_b64="DATA",
            avatar_mode="by-model",
            reviewer_provider="claude",
            number="10",
            round_num="1",
        )
        # F1 goes inline on src/uploader.ts:31-32; F2 stays expanded in the review body.
        self.assertEqual(len(payload["comments"]), 1)
        c0 = payload["comments"][0]
        self.assertEqual(c0["path"], "src/uploader.ts")
        self.assertEqual(c0["line"], 32)
        self.assertEqual(c0["start_line"], 31)
        self.assertEqual(c0["side"], "RIGHT")
        self.assertIn("**F1 — `issue`:** Missing rate limit", c0["body"])
        self.assertIn("*(inline)*", payload["body"])
        self.assertIn("soccer-owl.jpg", payload["body"])
        self.assertIn("### Compatibility", payload["body"])
        self.assertIn("https://github.com/meseer/fistful-api/blob/" + "a" * 40 + "/src/uploader.ts#L31-L32", payload["body"])
        # Fallback expands BOTH F1 and F2 cleanly without ```text blocks.
        self.assertIn("A caller can spam writes.", fallback)
        self.assertIn("Other file is untouched.", fallback)
        self.assertNotIn("```text", fallback)

    def test_legacy_custom_prompt_comment_passes_through(self):
        result = {
            "verdict": "Looks good.",
            "findings": [{"id": "F1", "label": "issue", "standard": "NONE", "title": "Legacy", "status": "open"}],
            "comment": "Custom prompt markdown body.",
        }
        payload, fallback = render.render_review(
            result,
            diff_text=SAMPLE_DIFF,
            repo="meseer/pitchside",
            head="b" * 40,
            footer="<sub>Round 1</sub>",
            marker="gaffer-review",
            data_b64="DATA",
        )
        self.assertEqual(payload["comments"], [])
        self.assertIn("Custom prompt markdown body.", payload["body"])
        self.assertEqual(payload["body"], fallback)

    def test_avatar_modes(self):
        self.assertIsNone(render.resolve_avatar("off", "claude", "seed"))
        self.assertEqual(render.resolve_avatar("by-model", "claude", "seed"), "soccer-owl")
        self.assertEqual(render.resolve_avatar("by-model", "antigravity", "seed"), "soccer-bot")
        self.assertEqual(render.resolve_avatar("by-model", "codex", "seed"), "soccer-fox")
        self.assertEqual(render.resolve_avatar("soccer-bulldog", "claude", "seed"), "soccer-bulldog")
        a1 = render.resolve_avatar("random", "claude", "repo:1:1:abc")
        a2 = render.resolve_avatar("random", "claude", "repo:1:1:abc")
        self.assertIn(a1, render.AVATARS)
        self.assertEqual(a1, a2)

    def test_escalated_and_open_resolution_outside_pr_and_prior_inline_dedup(self):
        """F2, F3 (outside_pr), F4 (reply hint), F5 (no duplicate inline threads across rounds)."""
        result = {
            "verdict": "1 escalated blocking finding and 1 new issue.",
            "compatibility": "Backward compatible.",
            "outside_pr": "Pre-existing retry loop in worker.ts has no jitter.",
            "findings": [
                {
                    "id": "F1",
                    "label": "blocking",
                    "standard": "NONE",
                    "title": "Disputed lock",
                    "status": "escalated",
                    "resolution": "Author prefers speed; I recommend keeping the lock to prevent races.",
                    "file": "src/uploader.ts",
                    "line": 32,
                    "what_happens": "Two writers race.",
                    "why": "Corrupts state.",
                    "fix": "Acquire lock.",
                },
                {
                    "id": "F2",
                    "label": "issue",
                    "standard": "NONE",
                    "title": "Still open check",
                    "status": "open",
                    "resolution": "Commit abcd fixed path A but missed path B.",
                    "file": "src/uploader.ts",
                    "line": 33,
                    "what_happens": "Path B panics.",
                    "why": "Unhandled nil.",
                    "fix": "Guard nil on path B.",
                },
            ],
            "comment": "",
        }
        payload, fallback = render.render_review(
            result,
            diff_text=SAMPLE_DIFF,
            repo="meseer/fistful-api",
            head="a" * 40,
            footer="<sub>Round 2</sub>",
            marker="gaffer-review",
            data_b64="DATA",
            round_num="2",
            prior_inline_ids={"F1"},
        )
        # F5: F1 was already posted inline in round 1 -> carried over in body; only new F2 goes inline.
        self.assertEqual(len(payload["comments"]), 1)
        self.assertIn("**F2 — `issue`:**", payload["comments"][0]["body"])
        self.assertIn("**Still open:** Commit abcd fixed path A but missed path B.", payload["comments"][0]["body"])
        # F2: F1 keeps [escalated] status and trade-off explanation in body and fallback.
        self.assertIn("**F1** `blocking` **[escalated]**", payload["body"])
        self.assertIn("**Escalated:** Author prefers speed", payload["body"])
        self.assertIn("**Escalated:** Author prefers speed", fallback)
        # F3: outside_pr renders in both review body and fallback.
        self.assertIn("### Outside this PR", payload["body"])
        self.assertIn("worker.ts", payload["body"])
        # F4: inline reply hint appears in review body when inline comments exist, not in issue-comment fallback.
        self.assertIn("Reply in one PR comment", payload["body"])
        self.assertNotIn("Reply in one PR comment", fallback)

    def test_custom_prompt_flag_always_preserves_comment_even_with_structured_fields(self):
        """F3: custom prompt.md repos keep `comment` verbatim even when the model fills new schema fields."""
        result = {
            "verdict": "1 issue.",
            "compatibility": "No API break.",
            "findings": [
                {
                    "id": "F1",
                    "label": "issue",
                    "standard": "STD-1",
                    "title": "Custom finding",
                    "status": "open",
                    "file": "src/uploader.ts",
                    "line": 32,
                    "what_happens": "Structured detail.",
                    "why": "Contract.",
                    "fix": "Change X.",
                }
            ],
            "comment": "Custom pitchside-formatted review body with custom sections.",
        }
        payload, fallback = render.render_review(
            result,
            diff_text=SAMPLE_DIFF,
            repo="meseer/pitchside",
            head="c" * 40,
            footer="<sub>Round 1</sub>",
            marker="pitchside-review",
            data_b64="DATA",
            custom_prompt=True,
        )
        self.assertEqual(payload["comments"], [])
        self.assertIn("Custom pitchside-formatted review body with custom sections.", payload["body"])
        self.assertEqual(payload["body"], fallback)


if __name__ == "__main__":
    unittest.main()
