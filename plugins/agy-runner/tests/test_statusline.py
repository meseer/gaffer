#!/usr/bin/env python3
"""Tests for plugins/agy-runner/scripts/statusline.py (zero-token Antigravity CLI statusLine)."""

from __future__ import annotations

import os
import subprocess
import sys
import unittest
from unittest import mock

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "scripts"))
import statusline  # noqa: E402


class AgyStatusLineTests(unittest.TestCase):
    def test_extract_dir_prefers_workspace_current_dir(self):
        payload = {
            "workspace": {
                "current_dir": "/Users/me/projects/fistful-api",
                "project_dir": "/Users/me/projects/other",
            },
            "cwd": "/tmp",
        }
        self.assertEqual(statusline.extract_dir(payload), "/Users/me/projects/fistful-api")

    def test_extract_dir_falls_back_to_project_dir_and_cwd(self):
        self.assertEqual(
            statusline.extract_dir({"workspace": {"project_dir": "/repo"}}),
            "/repo",
        )
        self.assertEqual(statusline.extract_dir({"cwd": "/cwd"}), "/cwd")
        self.assertEqual(statusline.extract_dir({}), "")

    def test_colorize_healthy_warning_offline_and_no_color(self):
        healthy = "runner: fistful-api-ci idle · 0 queued · 35G free"
        self.assertEqual(statusline.colorize(healthy, no_color=True), healthy)
        self.assertTrue(statusline.colorize(healthy, no_color=False).startswith(statusline.TURQUOISE))

        low_disk = "⚠ runner: fistful-api-ci idle · 0 queued · 4.2G free"
        self.assertTrue(statusline.colorize(low_disk, no_color=False).startswith(statusline.YELLOW))

        offline = "⚠ runner: fistful-api-ci offline · 0 queued · 35G free"
        self.assertTrue(statusline.colorize(offline, no_color=False).startswith(statusline.RED))

    def test_render_passes_dir_and_cache_ttl(self):
        fake = subprocess.CompletedProcess(
            args=[],
            returncode=0,
            stdout="runner: fistful-api-ci idle · 0 queued · 35G free\n",
            stderr="",
        )
        with mock.patch.object(statusline, "find_gaffer", return_value="/opt/homebrew/bin/gaffer"):
            with mock.patch.object(statusline.subprocess, "run", return_value=fake) as run_mock:
                out = statusline.render(
                    {"workspace": {"current_dir": "/Users/me/projects/fistful-api"}},
                    no_color=True,
                )
        self.assertEqual(out, "runner: fistful-api-ci idle · 0 queued · 35G free")
        called_cmd = run_mock.call_args[0][0]
        self.assertEqual(run_mock.call_args[1]["timeout"], statusline.STATUS_TIMEOUT_SECS)
        self.assertGreaterEqual(statusline.STATUS_TIMEOUT_SECS, 20.0)
        self.assertEqual(
            called_cmd,
            [
                "/opt/homebrew/bin/gaffer",
                "runner",
                "status",
                "--short",
                "--cache-ttl",
                "30s",
                "--dir",
                "/Users/me/projects/fistful-api",
            ],
        )

    def test_render_handles_missing_binary_and_timeout(self):
        with mock.patch.object(statusline, "find_gaffer", return_value=""):
            self.assertEqual(statusline.render({}, no_color=True), "⚠ runner: gaffer not found")

        with mock.patch.object(statusline, "find_gaffer", return_value="/opt/homebrew/bin/gaffer"):
            with mock.patch.object(
                statusline.subprocess,
                "run",
                side_effect=subprocess.TimeoutExpired(cmd="gaffer", timeout=5.0),
            ):
                self.assertEqual(
                    statusline.render({}, no_color=True),
                    "⚠ runner: status unavailable",
                )


if __name__ == "__main__":
    unittest.main()
