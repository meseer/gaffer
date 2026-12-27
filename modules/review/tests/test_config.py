#!/usr/bin/env python3
"""Tests for modules/review/config.py (.github/gaffer.yml parser and validator)."""

from __future__ import annotations

import os
import sys
import textwrap
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
import config  # noqa: E402


class GafferYmlConfig(unittest.TestCase):
    def test_parses_block_and_inline_lists_with_comments(self):
        raw = textwrap.dedent("""\
            # Top comment
            review:
              backends: [antigravity, claude, codex] # opt-in codex
              avatar: by-model
              high_risk:
                - src/queries.ts
                - "src/people.ts" # inline comment
              light:
                - 'generated/*'
            steward:
              areas:
                - auth
            dependabot:
              zero_minor_auto_merge: false
        """)
        parsed = config.parse_gaffer_yml(raw)
        self.assertEqual(parsed["review"]["backends"], ["antigravity", "claude", "codex"])
        self.assertEqual(parsed["review"]["avatar"], "by-model")
        self.assertEqual(parsed["review"]["high_risk"], ["src/queries.ts", "src/people.ts"])
        self.assertEqual(parsed["review"]["light"], ["generated/*"])
        self.assertEqual(parsed["steward"]["areas"], ["auth"])
        self.assertEqual(parsed["dependabot"]["zero_minor_auto_merge"], "false")

    def test_rejects_mistakes_with_line_numbers(self):
        cases = (
            ("unknown key", "review:\n  high-risk:\n    - a.ts\n", "line 2"),
            ("multiline inline list", "review:\n  backends: [\n    antigravity,\n  ]\n", "line 2"),
            ("tabs", "review:\n\thigh_risk:\n\t  - a.ts\n", "line 2"),
            ("scalar backends", "review:\n  backends: claude\n", "line 2"),
            ("unknown backend", "review:\n  backends: [gemini]\n", "line 2"),
            ("unknown avatar", "review:\n  avatar: pirate\n", "line 2"),
            ("list avatar", "review:\n  avatar: [film-owl]\n", "line 2"),
            ("block list avatar", "review:\n  avatar:\n    - film-owl\n", "line 2"),
            ("unknown section", "unknown:\n  foo: bar\n", "line 1"),
            ("unknown dependabot key", "dependabot:\n  foo: true\n", "line 2"),
            ("invalid dependabot bool", "dependabot:\n  zero_minor_auto_merge: maybe\n", "line 2"),
            ("list dependabot bool", "dependabot:\n  zero_minor_auto_merge: [true]\n", "line 2"),
            ("block list dependabot bool", "dependabot:\n  zero_minor_auto_merge:\n    - true\n", "line 2"),
        )
        for label, raw, expected_line in cases:
            with self.assertRaises(ValueError, msg=label) as ctx:
                config.parse_gaffer_yml(raw)
            self.assertIn(expected_line, str(ctx.exception), label)

    def test_merge_unions_globs_and_respects_explicit_backends_input(self):
        cfg = {
            "review": {
                "backends": ["antigravity", "claude", "codex"],
                "high_risk": ["src/queries.ts"],
                "light": ["generated/*"],
            }
        }
        merged = config.merge_review_config(
            cfg,
            high_risk_input="src/people.ts\nsrc/queries.ts\n",
            light_input="fixtures/*",
            backends_input="",
        )
        self.assertEqual(merged["high_risk_globs"], "src/queries.ts\nsrc/people.ts")
        self.assertEqual(merged["light_globs"], "generated/*\nfixtures/*")
        self.assertEqual(merged["backends"], '["antigravity","claude","codex"]')

        merged2 = config.merge_review_config(cfg, backends_input='["claude"]')
        self.assertEqual(merged2["backends"], '["claude"]')

    def test_empty_config_falls_back_to_default_backends(self):
        merged = config.merge_review_config({})
        self.assertEqual(merged["backends"], '["antigravity","claude"]')
        self.assertEqual(merged["high_risk_globs"], "")
        self.assertEqual(merged["light_globs"], "")
        self.assertEqual(merged["avatar"], "off")

    def test_merge_preserves_avatar_setting(self):
        merged = config.merge_review_config({"review": {"avatar": "random"}})
        self.assertEqual(merged["avatar"], "random")
        merged_named = config.merge_review_config({"review": {"avatar": "soccer-owl"}})
        self.assertEqual(merged_named["avatar"], "soccer-owl")


if __name__ == "__main__":
    unittest.main()
