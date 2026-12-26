#!/usr/bin/env python3
"""Tests for modules/review/agy_gate.py."""

from __future__ import annotations

import os
import sys
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
import agy_gate  # noqa: E402


def hook(name: str, **args) -> dict:
    return {"toolCall": {"name": name, "args": args}}


class AgyGate(unittest.TestCase):
    def test_allows_read_only_tools(self):
        for tool in ("read_file", "view_file", "list_dir", "grep_search", "find_by_name", "finish"):
            self.assertEqual(agy_gate.evaluate(hook(tool))["decision"], "allow", tool)

    def test_denies_write_and_network_tools(self):
        for tool in ("write_file", "edit_file", "search_web", "call_mcp_tool"):
            self.assertEqual(agy_gate.evaluate(hook(tool))["decision"], "deny", tool)

    def test_allows_single_read_only_git_commands(self):
        for cmd in (
            "git diff main...HEAD",
            "git diff --stat=200 main...HEAD",
            "git log -n 10 --oneline",
            "git show HEAD:src/api.ts",
            "git blame -L 1,20 src/api.ts",
        ):
            self.assertEqual(agy_gate.evaluate(hook("run_command", CommandLine=cmd))["decision"], "allow", cmd)

    def test_denies_dangerous_commands_and_flags(self):
        for kwargs in (
            {"CommandLine": "git status"},
            {"CommandLine": "git push origin main"},
            {"CommandLine": "git diff; rm -rf ."},
            {"CommandLine": "git diff | cat"},
            {"CommandLine": "git diff $(id)"},
            {"CommandLine": "git diff --output=/tmp/x"},
            {"CommandLine": "git diff --ext-diff"},
            {"CommandLine": "git diff -c core.pager=sh"},
            {"CommandLine": "git diff -ccore.pager=sh"},
            {"CommandLine": "git log --exec=id"},
            {"CommandLine": "git blame --contents=/etc/passwd src/api.ts"},
            {"CommandLine": "git blame --ignore-revs-file=/etc/passwd src/api.ts"},
            {"CommandLine": "git blame -S /etc/passwd src/api.ts"},
            {"CommandLine": "git diff -O/etc/passwd"},
            {"CommandLine": "git diff --no-index /etc/passwd /dev/null"},
            {"CommandLine": "git diff", "BypassSandbox": True},
            {"CommandLine": "cat /etc/passwd"},
        ):
            self.assertEqual(agy_gate.evaluate(hook("run_command", **kwargs))["decision"], "deny", kwargs)


if __name__ == "__main__":
    unittest.main()
