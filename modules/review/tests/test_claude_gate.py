#!/usr/bin/env python3
"""Unit tests for modules/review/claude_gate.py (checkout confinement & read-only enforcement)."""

from __future__ import annotations

import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
import claude_gate  # noqa: E402


class ClaudeGateTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name) / "repo"
        self.outside = Path(self.tmp.name) / "outside"
        self.root.mkdir()
        self.outside.mkdir()
        (self.root / "src.txt").write_text("ok\n")
        (self.outside / "secret.txt").write_text("secret\n")
        os.symlink(self.outside / "secret.txt", self.root / "escape-link.txt")

    def tearDown(self):
        self.tmp.cleanup()

    def _is_denied(self, res: dict) -> bool:
        return (res.get("hookSpecificOutput") or {}).get("permissionDecision") == "deny"

    def test_allows_reads_and_structured_output_inside_checkout(self):
        self.assertEqual(claude_gate.evaluate({"tool_name": "StructuredOutput", "tool_input": {}}, root=str(self.root)), {})
        self.assertEqual(
            claude_gate.evaluate({"tool_name": "Read", "tool_input": {"file_path": "src.txt"}}, root=str(self.root)),
            {},
        )
        self.assertEqual(
            claude_gate.evaluate({"tool_name": "Read", "tool_input": {"file_path": str(self.root / "src.txt")}}, root=str(self.root)),
            {},
        )
        self.assertEqual(
            claude_gate.evaluate({"tool_name": "Grep", "tool_input": {"pattern": "foo", "path": "."}}, root=str(self.root)),
            {},
        )
        self.assertEqual(
            claude_gate.evaluate({"tool_name": "Glob", "tool_input": {"pattern": "**/*.ts"}}, root=str(self.root)),
            {},
        )

    def test_blocks_reads_greps_globs_and_symlinks_outside_checkout(self):
        cases = (
            {"tool_name": "Read", "tool_input": {"file_path": str(self.outside / "secret.txt")}},
            {"tool_name": "Read", "tool_input": {"file_path": "../outside/secret.txt"}},
            {"tool_name": "Read", "tool_input": {"file_path": "escape-link.txt"}},
            {"tool_name": "Grep", "tool_input": {"pattern": "secret", "path": str(self.outside)}},
            {"tool_name": "Glob", "tool_input": {"pattern": "../*.txt"}},
            {"tool_name": "Glob", "tool_input": {"pattern": "*.txt", "path": str(self.outside)}},
            {"tool_name": "Edit", "tool_input": {"file_path": "src.txt"}},
            {"tool_name": "Write", "tool_input": {"file_path": "src.txt"}},
            {"tool_name": "WebFetch", "tool_input": {"url": "https://example.com"}},
        )
        for payload in cases:
            res = claude_gate.evaluate(payload, root=str(self.root))
            self.assertTrue(self._is_denied(res), f"expected deny for {payload}, got {res}")

    def test_allows_safe_git_and_blocks_output_noindex_and_shell_meta(self):
        for ok_cmd in (
            "git diff main..HEAD",
            "git diff --stat=200 main..HEAD",
            "git log -n 5 --oneline",
            "git show HEAD:src.txt",
            "git blame src.txt",
        ):
            res = claude_gate.evaluate({"tool_name": "Bash", "tool_input": {"command": ok_cmd}}, root=str(self.root))
            self.assertEqual(res, {}, f"expected allow for {ok_cmd!r}, got {res}")

        for bad_cmd in (
            f"git diff --output={self.outside / 'pwned.txt'}",
            "git diff --output=local.txt",
            f"git blame --contents={self.outside / 'secret.txt'} src.txt",
            f"git blame --ignore-revs-file={self.outside / 'secret.txt'} src.txt",
            f"git blame -S {self.outside / 'secret.txt'} src.txt",
            f"git diff -O{self.outside / 'secret.txt'}",
            f"git diff -O {self.outside / 'secret.txt'}",
            f"git diff --no-index {self.outside / 'secret.txt'} /dev/null",
            "git -c core.pager=sh log",
            f"git -C {self.outside} status",
            f"git --git-dir={self.outside} log",
            "git diff main..HEAD && cat /etc/passwd",
            "git diff main..HEAD > /tmp/out",
            f"git diff -- {self.outside / 'secret.txt'}",
            "git diff -- ../outside/secret.txt",
            "git diff -- escape-link.txt",
            "cat src.txt",
            "wc -l src.txt",  # disallowed unless allow_wc=True
        ):
            res = claude_gate.evaluate({"tool_name": "Bash", "tool_input": {"command": bad_cmd}}, root=str(self.root))
            self.assertTrue(self._is_denied(res), f"expected deny for {bad_cmd!r}, got {res}")

    def test_wc_allowed_only_for_steward_inside_checkout(self):
        res_ok = claude_gate.evaluate(
            {"tool_name": "Bash", "tool_input": {"command": "wc -l src.txt"}},
            root=str(self.root),
            allow_wc=True,
        )
        self.assertEqual(res_ok, {})

        for bad_wc in (
            f"wc -l {self.outside / 'secret.txt'}",
            "wc -l escape-link.txt",
            "wc --files0-from=/etc/passwd",
        ):
            res_bad = claude_gate.evaluate(
                {"tool_name": "Bash", "tool_input": {"command": bad_wc}},
                root=str(self.root),
                allow_wc=True,
            )
            self.assertTrue(self._is_denied(res_bad), f"expected deny for {bad_wc!r}")


if __name__ == "__main__":
    unittest.main()
