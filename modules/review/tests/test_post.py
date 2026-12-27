#!/usr/bin/env python3
"""Tests for modules/review/post.sh using a local mock `gh` executable."""

from __future__ import annotations

import json
import os
import stat
import subprocess
import tempfile
import textwrap
import unittest

POST_SH = os.path.join(os.path.dirname(__file__), "..", "post.sh")
HEAD = "a" * 40


class PostSh(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.log = os.path.join(self.tmp.name, "gh.log")
        self.bin_dir = os.path.join(self.tmp.name, "bin")
        os.makedirs(self.bin_dir)
        self.head_sha = HEAD
        self._write_mock_gh()

    def tearDown(self):
        self.tmp.cleanup()

    def _write_mock_gh(self):
        gh_path = os.path.join(self.bin_dir, "gh")
        script = textwrap.dedent(f"""\
            #!/usr/bin/env python3
            import json, os, sys
            args = sys.argv[1:]
            log_path = {self.log!r}
            head_sha = os.environ.get("MOCK_HEAD_SHA", {HEAD!r})
            if len(args) >= 2 and args[0] == "api" and "/pulls/" in args[1] and not args[1].endswith("/reviews") and "--jq" in args:
                print(head_sha)
                sys.exit(0)
            entry = {{"args": args}}
            for i, a in enumerate(args):
                if a == "-F" and i + 1 < len(args) and args[i + 1].startswith("body=@"):
                    with open(args[i + 1][len("body=@"):]) as f:
                        entry["body"] = f.read()
                elif a == "--input" and i + 1 < len(args):
                    with open(args[i + 1]) as f:
                        payload = json.load(f)
                    entry["payload"] = payload
                    entry["body"] = payload.get("body", "")
            if os.environ.get("MOCK_FAIL_REVIEW") == "1" and any(a.endswith("/reviews") for a in args):
                with open(log_path, "a") as f:
                    f.write(json.dumps(entry) + "\\n")
                sys.stderr.write("HTTP 422: Validation Failed\\n")
                sys.exit(1)
            with open(log_path, "a") as f:
                f.write(json.dumps(entry) + "\\n")
            if "--jq" in args and ".html_url" in args:
                print("https://github.com/meseer/fistful-api/pull/1#pullrequestreview-1")
        """)
        with open(gh_path, "w") as f:
            f.write(script)
        os.chmod(gh_path, os.stat(gh_path).st_mode | stat.S_IXUSR)

    def _run(self, result_obj: dict | None, extra_env: dict[str, str] | None = None):
        env = {
            **os.environ,
            "PATH": f"{self.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "meseer/fistful-api",
            "NUMBER": "1",
            "HEAD": HEAD,
            "TIER": "normal",
            "ROUND": "1",
            "MODEL": "gemini-4-neon-medium",
            "MARKER": "gaffer-review",
            "STATUS_CONTEXT": "review",
            **(extra_env or {}),
        }
        if result_obj is not None:
            result_path = os.path.join(self.tmp.name, "result.json")
            with open(result_path, "w") as f:
                json.dump(result_obj, f)
            env["RESULT"] = result_path
        res = subprocess.run(["bash", POST_SH], env=env, text=True, capture_output=True)
        calls = []
        if os.path.exists(self.log):
            with open(self.log) as f:
                calls = [json.loads(line) for line in f if line.strip()]
        return res, calls

    def test_success_with_only_suggestions(self):
        res, calls = self._run(
            {
                "verdict": "No blocking findings.",
                "findings": [{"id": "F1", "label": "suggestion", "standard": "NONE", "title": "Rename", "status": "open"}],
                "comment": "No blocking findings.",
            },
            {"AUTHOR_PROVIDER": "claude", "REVIEWER_PROVIDER": "antigravity"},
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(len(calls), 2)
        self.assertIn("<!-- gaffer-review -->", calls[0]["body"])
        self.assertIn(f"<!-- gaffer-review-head: {HEAD} -->", calls[0]["body"])
        self.assertNotIn("author: unknown", calls[0]["body"])
        self.assertNotIn("same-provider", calls[0]["body"])
        self.assertIn("state=success", calls[1]["args"])

    def test_footer_notes_unknown_author(self):
        res, calls = self._run(
            {"verdict": "Looks good.", "findings": [], "comment": "Looks good."},
            {"AUTHOR_PROVIDER": "", "REVIEWER_PROVIDER": "antigravity"},
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("author: unknown", calls[0]["body"])

    def test_footer_notes_same_provider_review(self):
        res, calls = self._run(
            {"verdict": "Looks good.", "findings": [], "comment": "Looks good."},
            {"AUTHOR_PROVIDER": "antigravity", "REVIEWER_PROVIDER": "antigravity"},
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("same-provider review (author: antigravity)", calls[0]["body"])

    def test_failure_with_open_blocking_finding(self):
        res, calls = self._run({
            "verdict": "1 blocking finding.",
            "findings": [{"id": "F1", "label": "blocking", "standard": "NONE", "title": "Auth bypass", "status": "open"}],
            "comment": "1 blocking finding.",
        })
        self.assertEqual(res.returncode, 1)
        self.assertIn("state=failure", calls[1]["args"])

    def test_missing_result_sets_error_status(self):
        res, calls = self._run(None, {"WHY": "antigravity=quota limit, claude=no token"})
        self.assertEqual(res.returncode, 1)
        self.assertIn("<!-- gaffer-review-failed -->", calls[0]["body"])
        self.assertIn("antigravity=quota limit, claude=no token", calls[0]["body"])
        self.assertIn("gaffer auth claude meseer/fistful-api", calls[0]["body"])
        self.assertIn("state=error", calls[1]["args"])

    def test_missing_result_not_logged_in_gives_login_hint(self):
        res, calls = self._run(None, {"WHY": "antigravity=not enabled, claude=not logged in, codex=not enabled"})
        self.assertEqual(res.returncode, 1)
        self.assertIn("missing, expired or revoked", calls[0]["body"])
        self.assertIn("gaffer auth claude meseer/fistful-api", calls[0]["body"])

    def test_missing_result_dependabot_no_token_explains_dependabot_secrets(self):
        res, calls = self._run(
            None,
            {"WHY": "antigravity=not enabled, claude=no token (Dependabot PR has no Actions secrets), codex=not enabled"},
        )
        self.assertEqual(res.returncode, 1)
        self.assertIn("--app dependabot", calls[0]["body"])
        self.assertIn("repository owner (`meseer`)", calls[0]["body"])
        self.assertIn("issue_comment", calls[0]["body"])
        self.assertIn("antigravity=not enabled", calls[0]["body"])

    def test_missing_result_fork_no_token_explains_fork_limits(self):
        res, calls = self._run(
            None,
            {"WHY": "antigravity=fork PR (self-hosted skipped), claude=no token (fork PR has no Actions secrets), codex=not enabled"},
        )
        self.assertEqual(res.returncode, 1)
        self.assertIn("withholds Actions secrets from fork", calls[0]["body"])
        self.assertIn("repository owner (`meseer`)", calls[0]["body"])

    def test_stale_head_does_not_post(self):
        res, calls = self._run(
            {"verdict": "No findings.", "findings": [], "comment": "No findings."},
            {"MOCK_HEAD_SHA": "b" * 40},
        )
        self.assertEqual(res.returncode, 0)
        self.assertEqual(calls, [])

    def test_posts_inline_pr_review_with_avatar_badge(self):
        diff_path = os.path.join(self.tmp.name, "diff.patch")
        with open(diff_path, "w") as f:
            f.write(textwrap.dedent("""\
                diff --git a/app.py b/app.py
                --- a/app.py
                +++ b/app.py
                @@ -1,2 +1,3 @@
                 x = 1
                +y = eval(user_input)
                 z = 3
            """))
        res, calls = self._run(
            {
                "verdict": "1 blocking finding.",
                "findings": [{
                    "id": "F1",
                    "label": "blocking",
                    "standard": "SEC-1",
                    "title": "Unsafe eval",
                    "status": "open",
                    "file": "app.py",
                    "line": 2,
                    "what_happens": "Arbitrary code execution.",
                    "why": "User input reaches eval().",
                    "fix": "Parse safely.",
                }],
                "comment": "legacy fallback",
            },
            {"DIFF_FILE": diff_path, "AVATAR_MODE": "by-model", "REVIEWER_PROVIDER": "claude"},
        )
        self.assertEqual(res.returncode, 1)
        self.assertEqual(len(calls), 2)
        self.assertIn("repos/meseer/fistful-api/pulls/1/reviews", calls[0]["args"])
        payload = calls[0]["payload"]
        self.assertEqual(len(payload["comments"]), 1)
        self.assertEqual(payload["comments"][0]["path"], "app.py")
        self.assertEqual(payload["comments"][0]["line"], 2)
        self.assertIn("soccer-owl.jpg", payload["body"])
        self.assertIn("*(inline)*", payload["body"])
        self.assertIn("state=failure", calls[1]["args"])

    def test_falls_back_to_issue_comment_when_pr_review_api_returns_422(self):
        diff_path = os.path.join(self.tmp.name, "diff.patch")
        with open(diff_path, "w") as f:
            f.write("diff --git a/app.py b/app.py\n--- a/app.py\n+++ b/app.py\n@@ -1,1 +1,2 @@\n a\n+b\n")
        res, calls = self._run(
            {
                "verdict": "1 issue.",
                "findings": [{
                    "id": "F1",
                    "label": "issue",
                    "standard": "NONE",
                    "title": "Bug",
                    "status": "open",
                    "file": "app.py",
                    "line": 2,
                    "what_happens": "Crashes.",
                    "why": "Nil deref.",
                    "fix": "Check nil.",
                }],
                "comment": "legacy",
            },
            {"DIFF_FILE": diff_path, "MOCK_FAIL_REVIEW": "1"},
        )
        self.assertEqual(res.returncode, 1)
        self.assertEqual(len(calls), 3)
        self.assertIn("repos/meseer/fistful-api/pulls/1/reviews", calls[0]["args"])
        self.assertIn("repos/meseer/fistful-api/issues/1/comments", calls[1]["args"])
        # Fallback issue comment expands the finding inline in the body instead of marking it *(inline)*.
        self.assertNotIn("*(inline)*", calls[1]["body"])
        self.assertIn("**What happens:** Crashes.", calls[1]["body"])
        self.assertIn("state=failure", calls[2]["args"])


if __name__ == "__main__":
    unittest.main()
