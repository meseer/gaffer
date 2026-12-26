#!/usr/bin/env python3
"""Tests for modules/review/config.py (.github/gaffer.yml parser and merger)."""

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
              high_risk:
                - src/queries.ts
                - "src/people.ts" # inline comment
              light:
                - 'generated/*'
            steward:
              areas:
                - auth
        """)
        parsed = config.parse_gaffer_yml(raw)
        self.assertEqual(parsed["review"]["backends"], ["antigravity", "claude", "codex"])
        self.assertEqual(parsed["review"]["high_risk"], ["src/queries.ts", "src/people.ts"])
        self.assertEqual(parsed["review"]["light"], ["generated/*"])
        self.assertEqual(parsed["steward"]["areas"], ["auth"])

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

        # Explicit workflow input overrides gaffer.yml backends.
        merged2 = config.merge_review_config(cfg, backends_input='["claude"]')
        self.assertEqual(merged2["backends"], '["claude"]')

    def test_empty_config_falls_back_to_default_backends(self):
        merged = config.merge_review_config({})
        self.assertEqual(merged["backends"], '["antigravity","claude"]')
        self.assertEqual(merged["high_risk_globs"], "")
        self.assertEqual(merged["light_globs"], "")


if __name__ == "__main__":
    unittest.main()
