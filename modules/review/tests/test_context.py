#!/usr/bin/env python3
"""Tests for modules/review/context.sh merging issue comments, PR reviews, and inline comments."""

from __future__ import annotations

import json
import os
import stat
import subprocess
import tempfile
import textwrap
import unittest

CONTEXT_SH = os.path.join(os.path.dirname(__file__), "..", "context.sh")
HEAD = "c" * 40


class ContextSh(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.bin_dir = os.path.join(self.tmp.name, "bin")
        self.out_dir = os.path.join(self.tmp.name, "out")
        os.makedirs(self.bin_dir)

    def tearDown(self):
        self.tmp.cleanup()

    def _write_mock_gh(self, comments: list, reviews: list, inline_comments: list):
        gh_path = os.path.join(self.bin_dir, "gh")
        responses = {
            "pr": {
                "number": 7,
                "title": "Test PR",
                "body": "",
                "base": {"ref": "main"},
                "head": {"ref": "agy/test", "sha": HEAD, "repo": {"full_name": "meseer/gaffer"}},
                "labels": [],
                "state": "open",
            },
            "files": [{"filename": "README.md"}],
            "commits": [],
            "comments": comments,
            "reviews": reviews,
            "inline": inline_comments,
        }
        data_path = os.path.join(self.tmp.name, "responses.json")
        with open(data_path, "w") as f:
            json.dump(responses, f)

        script = textwrap.dedent(f"""\
            #!/usr/bin/env python3
            import json, sys
            args = sys.argv[1:]
            data = json.load(open({data_path!r}))
            endpoint = args[1] if len(args) > 1 else ""
            if "-H" in args and "application/vnd.github.diff" in args:
                print("diff --git a/README.md b/README.md")
            elif endpoint.endswith("/pulls/7/files"):
                if "--jq" in args:
                    for item in data["files"]:
                        print(item["filename"])
                else:
                    print(json.dumps(data["files"]))
            elif endpoint.endswith("/pulls/7/commits"):
                print(json.dumps(data["commits"]))
            elif endpoint.endswith("/pulls/7/reviews"):
                print(json.dumps(data["reviews"]))
            elif endpoint.endswith("/pulls/7/comments"):
                print(json.dumps(data["inline"]))
            elif endpoint.endswith("/issues/7/comments"):
                print(json.dumps(data["comments"]))
            elif endpoint.endswith("/pulls/7"):
                print(json.dumps(data["pr"]))
        """)
        with open(gh_path, "w") as f:
            f.write(script)
        os.chmod(gh_path, os.stat(gh_path).st_mode | stat.S_IXUSR)

    def test_merges_issue_comments_pr_reviews_and_inline_comments_chronologically(self):
        self._write_mock_gh(
            comments=[
                {
                    "id": 1,
                    "created_at": "2026-01-01T00:00:00Z",
                    "user": {"login": "github-actions[bot]"},
                    "body": "Round 1 issue comment\n<!-- gaffer-review -->\n<!-- gaffer-review-head: " + "1" * 40 + " -->",
                },
                {
                    "id": 2,
                    "created_at": "2026-01-01T01:00:00Z",
                    "user": {"login": "meseer"},
                    "body": "Addressed F1.",
                },
            ],
            reviews=[
                {
                    "id": 100,
                    "submitted_at": "2026-01-01T02:00:00Z",
                    "user": {"login": "gaffer[bot]"},
                    "body": "Round 2 PR review\n<!-- gaffer-review -->\n<!-- gaffer-review-head: " + "2" * 40 + " -->",
                },
                {
                    "id": 101,
                    "submitted_at": None,
                    "user": {"login": "gaffer[bot]"},
                    "body": "Pending review should not count\n<!-- gaffer-review -->",
                },
            ],
            inline_comments=[
                {
                    "id": 200,
                    "pull_request_review_id": 100,
                    "created_at": "2026-01-01T02:00:01Z",
                    "user": {"login": "gaffer[bot]"},
                    "path": "app.py",
                    "line": 42,
                    "body": "**F2 — `issue`:** Null deref",
                },
                {
                    "id": 201,
                    "pull_request_review_id": 102,
                    "created_at": "2026-01-01T02:05:00Z",
                    "user": {"login": "contributor"},
                    "path": "app.py",
                    "line": 42,
                    "body": "Fixed in next commit.",
                },
            ],
        )
        env = {
            **os.environ,
            "PATH": f"{self.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "meseer/gaffer",
            "GAFFER_BOT_LOGIN": "gaffer[bot]",
            "MARKER": "gaffer-review",
        }
        res = subprocess.run(["bash", CONTEXT_SH, "7", self.out_dir], env=env, text=True, capture_output=True)
        self.assertEqual(res.returncode, 0, res.stderr)
        # 1 legacy issue-comment review + 1 submitted PR review (pending ignored) => round 3
        self.assertIn("round=3", res.stdout)
        with open(os.path.join(self.out_dir, "thread.md")) as f:
            thread = f.read()
        self.assertIn("### reviewer at 2026-01-01T00:00:00Z", thread)
        self.assertIn("### meseer at 2026-01-01T01:00:00Z", thread)
        self.assertIn("### reviewer (review) at 2026-01-01T02:00:00Z", thread)
        self.assertIn("### reviewer (inline `app.py:42`) at 2026-01-01T02:00:01Z", thread)
        self.assertIn("### contributor (inline `app.py:42`) at 2026-01-01T02:05:00Z", thread)
        self.assertNotIn("Pending review should not count", thread)
        # Verify chronological ordering
        self.assertLess(thread.index("Round 1 issue comment"), thread.index("Addressed F1."))
        self.assertLess(thread.index("Addressed F1."), thread.index("Round 2 PR review"))
        self.assertLess(thread.index("Round 2 PR review"), thread.index("**F2"))
        self.assertLess(thread.index("**F2"), thread.index("Fixed in next commit."))
        # Verify prior-inline-ids.txt records F2 from the trusted prior inline comment
        with open(os.path.join(self.out_dir, "prior-inline-ids.txt")) as f:
            prior_ids = [line.strip() for line in f if line.strip()]
        self.assertEqual(prior_ids, ["F2"])


if __name__ == "__main__":
    unittest.main()
