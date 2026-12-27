#!/usr/bin/env python3
"""Tests for modules/review/default-tier.sh."""

from __future__ import annotations

import os
import subprocess
import unittest

SCRIPT = os.path.join(os.path.dirname(__file__), "..", "default-tier.sh")


def classify(paths: list[str], extra_env: dict[str, str] | None = None) -> str:
    env = {**os.environ, **(extra_env or {})}
    res = subprocess.run(
        ["bash", SCRIPT],
        input="\n".join(paths) + "\n",
        text=True,
        capture_output=True,
        env=env,
        check=True,
    )
    return res.stdout.strip()


class DefaultTier(unittest.TestCase):
    def test_docs_and_tests_only_are_light(self):
        self.assertEqual(classify(["README.md", "docs/design.md", "test/auth.test.ts", "tests/unit/test_login.py"]), "light")

    def test_regular_source_and_lockfiles_are_normal(self):
        for path in (
            "src/device.ts",
            "client/http.ts",
            "src/urls.ts",
            "src/clock.ts",
            "blocks/header.ts",
            "ui/keyboard.ts",
            "src/logging.ts",
            "src/dialogIndex.ts",
            "src/designIndex.ts",
            "src/lesson.ts",
            "src/blossom.ts",
            "src/acorn.ts",
            "src/display.ts",
            "package-lock.json",
            "pnpm-lock.yaml",
            "Cargo.lock",
        ):
            self.assertEqual(classify(["README.md", path]), "normal", path)

    def test_high_risk_paths_win_over_light_and_normal(self):
        for path in (
            ".github/workflows/deploy.yml",
            "actions/review-prepare/action.yml",
            "migrations-uploader/0004_days.sql",
            "contract/calls.tsp",
            "wrangler.jsonc",
            "public/_headers",
            "_headers",
            "admin/index.ts",
            "src/auth.ts",
            "src/authService.ts",
            "src/authentication.ts",
            "src/authorization.ts",
            "src/tokenStore.ts",
            "src/encryption.ts",
            "src/keyStore.kt",
            "src/backups.ts",
            "src/passkey.ts",
            "src/credentials.ts",
            "src/pages/SignIn.tsx",
            "src/sign-in.ts",
            "src/login.ts",
            "src/log-in.ts",
            "src/verifyJwt.ts",
            "src/JWTVerifier.ts",
            "src/csrfGuard.ts",
            "src/CSRFGuard.java",
            "src/cors.ts",
            "src/CORSMiddleware.ts",
            "src/cspHeaders.ts",
            "src/ssoCallback.ts",
            "src/SSOCallback.ts",
            "src/auth-lock.ts",
            "client/key-lock.ts",
            "client/lock.ts",
            "client/keys.ts",
            "client/backup.ts",
            "src/rls.ts",
            "scripts/invite.ts",
            "test/isolation.test.ts",
            "scripts/deploy.ts",
        ):
            self.assertEqual(classify(["README.md", "src/device.ts", path]), "high", path)

    def test_custom_glob_overrides_beat_built_in_light_rules(self):
        self.assertEqual(classify(["src/queries.ts"], {"HIGH_RISK_GLOBS": "src/queries.ts"}), "high")
        self.assertEqual(classify(["modules/review/prompt-base.md"], {"HIGH_RISK_GLOBS": "modules/*"}), "high")
        self.assertEqual(classify(["test/isolation.test.ts"], {"HIGH_RISK_GLOBS": "test/isolation.test.ts"}), "high")
        self.assertEqual(classify(["generated/notes.txt"], {"LIGHT_GLOBS": "generated/*"}), "light")


if __name__ == "__main__":
    unittest.main()
