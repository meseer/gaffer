#!/usr/bin/env python3
"""Tests for plugins/agy-runner/scripts/runner_hook.py (zero-token Antigravity hook)."""

from __future__ import annotations

import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "scripts"))
import runner_hook  # noqa: E402

HEALTHY_SNAP = {
    "measured_at": "2026-12-26T08:00:00Z",
    "cached": True,
    "volume": "/System/Volumes/Data",
    "free_gb": 35.4,
    "low_disk_gb": 5.0,
    "current_repo": "meseer/fistful-api",
    "runners": [
        {
            "repo": "meseer/fistful-api",
            "name": "fistful-api-ci",
            "status": "online",
            "busy": False,
            "queued": 0,
            "job": None,
        }
    ],
    "problems": [],
}

OFFLINE_SNAP = {
    **HEALTHY_SNAP,
    "runners": [{**HEALTHY_SNAP["runners"][0], "status": "offline"}],
    "problems": [
        {
            "severity": "error",
            "kind": "runner_offline",
            "repo": "meseer/fistful-api",
            "runner": "fistful-api-ci",
            "text": "fistful-api-ci offline",
        }
    ],
}


class AgyRunnerHook(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()

    def tearDown(self):
        self.tmp.cleanup()

    def _payload(self, event: str, invocation: int = 0) -> dict:
        return {
            "hookEventName": event,
            "conversationId": "conv-1",
            "invocationNum": invocation,
            "cwd": "/tmp",
            "artifactDirectoryPath": self.tmp.name,
        }

    def test_session_start_emits_zero_token_user_markdown(self):
        out = runner_hook.handle(self._payload("SessionStart"), snap=HEALTHY_SNAP)
        steps = out["injectSteps"]
        self.assertEqual(len(steps), 1)
        msg = steps[0]["systemMessage"]
        # Zero tokens sent to model!
        self.assertEqual(msg["systemMessage"], "")
        self.assertIn("fistful-api-ci", msg["metadata"]["user_markdown"])
        self.assertIn("35G free", msg["metadata"]["user_markdown"])

    def test_pre_invocation_is_silent_when_healthy_and_on_followup_calls(self):
        self.assertEqual(runner_hook.handle(self._payload("PreInvocation", 0), snap=HEALTHY_SNAP), {})
        self.assertEqual(runner_hook.handle(self._payload("PreInvocation", 1), snap=OFFLINE_SNAP), {})

    def test_pre_invocation_alerts_once_on_problem_and_resets_when_healthy(self):
        out1 = runner_hook.handle(self._payload("PreInvocation", 0), snap=OFFLINE_SNAP)
        self.assertEqual(out1["injectSteps"][0]["systemMessage"]["systemMessage"], "")
        self.assertIn("⚠", out1["injectSteps"][0]["systemMessage"]["metadata"]["user_markdown"])

        # Same problem on next turn is debounced.
        self.assertEqual(runner_hook.handle(self._payload("PreInvocation", 0), snap=OFFLINE_SNAP), {})

        # Recovery clears state silently.
        self.assertEqual(runner_hook.handle(self._payload("PreInvocation", 0), snap=HEALTHY_SNAP), {})

        # Subsequent failure alerts again.
        out2 = runner_hook.handle(self._payload("PreInvocation", 0), snap=OFFLINE_SNAP)
        self.assertIn("injectSteps", out2)

    def test_fluctuating_low_disk_alerts_only_once(self):
        low1 = {
            **HEALTHY_SNAP,
            "free_gb": 4.9,
            "problems": [{"severity": "warning", "kind": "low_disk", "text": "disk low, 4.9G free"}],
        }
        low2 = {
            **HEALTHY_SNAP,
            "free_gb": 4.6,
            "problems": [{"severity": "warning", "kind": "low_disk", "text": "disk low, 4.6G free"}],
        }
        out1 = runner_hook.handle(self._payload("PreInvocation", 0), snap=low1)
        self.assertIn("injectSteps", out1)
        # Changing free space (4.9 -> 4.6G) has the same stable key and does not re-alert.
        self.assertEqual(runner_hook.handle(self._payload("PreInvocation", 0), snap=low2), {})

    def test_timeouts_and_cache_ttl_stay_within_hooks_json_limits(self):
        old = os.environ.get("GAFFER_BIN")
        os.environ["GAFFER_BIN"] = "/usr/local/bin/gaffer"
        try:
            pre_cmd, pre_timeout = runner_hook._status_command_params("PreInvocation", "/tmp")
            start_cmd, start_timeout = runner_hook._status_command_params("SessionStart", "/tmp")
        finally:
            if old is None:
                os.environ.pop("GAFFER_BIN", None)
            else:
                os.environ["GAFFER_BIN"] = old
        self.assertIn("5m", pre_cmd)
        self.assertLess(pre_timeout, 5.0)
        self.assertIn("30s", start_cmd)
        self.assertLess(start_timeout, 10.0)


if __name__ == "__main__":
    unittest.main()
