#!/usr/bin/env python3
"""Static contract tests for gaffer workflows, actions, and docs."""

from __future__ import annotations

import ast
import itertools
import os
import re
import shutil
import subprocess
import tempfile
import textwrap
import unittest

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", ".."))


def read(rel: str) -> str:
    with open(os.path.join(ROOT, rel)) as f:
        return f.read()


def run_blocks(rel: str, step: str) -> list[str]:
    """Return the `run: |` script of every step called `step` in a workflow or action."""
    blocks = []
    lines = read(rel).splitlines()
    for i, line in enumerate(lines):
        if line.strip() != f"- name: {step}":
            continue
        j = next(k for k in range(i, len(lines)) if lines[k].strip() == "run: |")
        indent = len(lines[j]) - len(lines[j].lstrip())
        body = itertools.takewhile(
            lambda l: not l.strip() or len(l) - len(l.lstrip()) > indent, lines[j + 1:])
        blocks.append(textwrap.dedent("\n".join(body)))
    return blocks


class ClaudeExecutionMode(unittest.TestCase):
    """Runs the real step scripts with a fake `claude` on PATH."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        self.fake = os.path.join(self.tmp, ".local", "bin", "claude")
        os.makedirs(os.path.dirname(self.fake))

    def install_claude(self, body: str = "exit 0"):
        with open(self.fake, "w") as f:
            f.write(f"#!/bin/bash\n{body}\n")
        os.chmod(self.fake, 0o755)

    def run_script(self, script: str, **env) -> subprocess.CompletedProcess:
        # Hide a real Homebrew claude on the developer's machine.
        script = script.replace("/opt/homebrew/bin:", "")
        base = {"HOME": self.tmp, "PATH": "/usr/bin:/bin", "RUNNER_TEMP": self.tmp,
                "GITHUB_OUTPUT": os.path.join(self.tmp, "out"),
                "GITHUB_STEP_SUMMARY": os.path.join(self.tmp, "summary")}
        return subprocess.run(["bash", "-c", script], cwd=self.tmp, env={**base, **env},
                              capture_output=True, text=True, timeout=30)

    def mode(self, script: str, runner: str, token: bool, same_repo: bool = True) -> str:
        out = os.path.join(self.tmp, "out")
        open(out, "w").close()
        proc = self.run_script(script, RUNNER_ENVIRONMENT=runner, HAS_TOKEN=str(token).lower(),
                               SAME_REPO=str(same_repo).lower(), EVENT_NAME="pull_request", ACTOR="me")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        with open(out) as f:
            return dict(l.split("=", 1) for l in f.read().splitlines())["mode"]

    def test_self_hosted_runs_claude_directly_and_hosted_uses_the_action(self):
        reviews = (run_blocks("actions/review-claude/action.yml", "Choose Claude execution mode")
                   + run_blocks(".github/workflows/review.yml", "Check Claude availability"))
        stewards = (run_blocks("actions/steward-claude/action.yml", "Choose Claude execution mode")
                    + run_blocks(".github/workflows/steward.yml", "Check Claude availability"))
        self.assertEqual((len(reviews), len(stewards)), (3, 2))
        for script in reviews + stewards:
            if os.path.exists(self.fake):
                os.remove(self.fake)
            self.assertEqual(self.mode(script, "self-hosted", token=True), "action")
            self.assertEqual(self.mode(script, "self-hosted", token=False), "skip")
            self.install_claude()
            self.assertEqual(self.mode(script, "self-hosted", token=True), "local")
            self.assertEqual(self.mode(script, "self-hosted", token=False), "local")
            self.assertEqual(self.mode(script, "github-hosted", token=True), "action")
            self.assertEqual(self.mode(script, "github-hosted", token=False), "skip")
        for script in reviews:
            self.assertEqual(self.mode(script, "self-hosted", token=True, same_repo=False), "action")

    @unittest.skipUnless(shutil.which("jq", path="/usr/bin:/bin"), "needs jq")
    def test_direct_run_prefers_the_runner_login_then_the_secret(self):
        for rel, step, ctx in (
            ("actions/review-claude/action.yml", "Run local Claude Code review", ".review-context"),
            ("actions/steward-claude/action.yml", "Run local Claude Code steward", ".steward-context"),
        ):
            self.assertIn("CLAUDE_CODE_OAUTH_TOKEN: ${{ inputs.claude_code_oauth_token }}", read(rel))
            (script,) = run_blocks(rel, step)
            subprocess.run(["git", "init", "-q", self.tmp], check=True)
            schema = os.path.join(self.tmp, ctx, "config", ".gaffer")
            os.makedirs(schema)
            with open(os.path.join(schema, "schema.json"), "w") as f:
                f.write("{}")
            home = tempfile.mkdtemp()
            self.addCleanup(shutil.rmtree, home)
            self.fake = os.path.join(home, ".local", "bin", "claude")
            os.makedirs(os.path.dirname(self.fake))
            self.install_claude('echo "${CLAUDE_CODE_OAUTH_TOKEN-UNSET}" > "$HOME/seen"')
            token_file = os.path.join(home, ".config", "gaffer", "claude-oauth-token")
            for secret, stored, want in (("secret", "", "secret"), ("", "", "UNSET"),
                                         ("secret", "file", "file"), ("", "file", "file")):
                if stored:
                    os.makedirs(os.path.dirname(token_file), exist_ok=True)
                    with open(token_file, "w") as f:
                        f.write(stored + "\n")
                proc = self.run_script(
                    script, HOME=home, CLAUDE_CODE_OAUTH_TOKEN=secret, MODEL="m", EFFORT="e", TURNS="1",
                    NUMBER="1", HEAD="h", ROUND="1", TIER="t", REPO="o/r", GATE_SETTINGS="s",
                    GITHUB_ACTION_PATH=os.path.join(ROOT, os.path.dirname(rel)))
                with open(os.path.join(home, "seen")) as f:
                    self.assertEqual(f.read().strip(), want, rel)
                if stored:
                    self.assertIn("::add-mask::file", proc.stdout)


class ReleaseNotesStartTag(unittest.TestCase):
    """Runs the real publish script with a fake `gh` against a temporary origin."""

    def start_tag(self, tag: str, tags: list[str]) -> str | None:
        """Return the `--notes-start-tag` that releasing `tag` passes to `gh release create`."""
        with tempfile.TemporaryDirectory() as tmp:
            origin, bin_dir = os.path.join(tmp, "origin"), os.path.join(tmp, "bin")
            os.makedirs(bin_dir)
            env = {"HOME": tmp, "PATH": f"{bin_dir}:/usr/bin:/bin", "TAG": tag,
                   "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1",
                   "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
                   "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com"}

            def git(*args: str) -> None:
                subprocess.run(["git", *args], cwd=tmp, env=env, check=True, capture_output=True)

            git("init", "-q", origin)
            git("-C", origin, "commit", "-q", "--allow-empty", "-m", "c")
            for name in tags:
                git("-C", origin, "tag", name)
            git("clone", "-q", "--no-tags", origin, "work")
            fake = os.path.join(bin_dir, "gh")
            with open(fake, "w") as f:
                f.write('#!/bin/bash\n[ "$2" = view ] && exit 1\nprintf "%s\\n" "$@" > "$HOME/args"\n')
            os.chmod(fake, 0o755)
            (script,) = run_blocks(".github/workflows/release-cli.yml", "Publish GitHub Release")
            proc = subprocess.run(["bash", "-c", script], cwd=os.path.join(tmp, "work"), env=env,
                                  capture_output=True, text=True, timeout=30)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            with open(os.path.join(tmp, "args")) as f:
                args = f.read().splitlines()
        self.assertEqual(args[:3], ["release", "create", tag])
        self.assertEqual("--prerelease" in args, "-" in tag)
        flag = "--notes-start-tag"
        return args[args.index(flag) + 1] if flag in args else None

    def test_each_release_is_compared_with_the_one_before_it(self):
        # `v0` is the moving major tag, which is never a release.
        tags = ["v0", "v0.6.0", "v0.7.0-rc1", "v0.7.0-rc2", "v0.7.0", "v0.8.0-rc1", "v0.9.0", "v0.10.0"]
        for tag, want in (
            ("v0.6.0", None),             # the first release has nothing to compare with
            ("v0.7.0-rc1", "v0.6.0"),
            ("v0.7.0-rc2", "v0.7.0-rc1"),
            ("v0.7.0", "v0.6.0"),         # a stable release skips its candidates
            ("v0.8.0-rc1", "v0.7.0"),     # and sorts after them
            ("v0.10.0", "v0.9.0"),        # by version, not by spelling
        ):
            with self.subTest(tag=tag):
                self.assertEqual(self.start_tag(tag, tags), want)


class WorkflowContracts(unittest.TestCase):
    def test_verdict_failure_step_runs_when_cooldown_recording_fails(self):
        """F2: Report review failure must include !cancelled() so a failed quota step does not skip it."""
        text = read("actions/review-verdict/action.yml")
        match = re.search(
            r"-\s+name:\s+Report review failure\s*\n\s+if:\s*(.+)",
            text,
        )
        self.assertIsNotNone(match, "Report review failure step not found")
        cond = match.group(1)
        self.assertIn("!cancelled()", cond)
        self.assertIn("steps.quota.outcome != 'success'", cond)

    def test_default_backends_omit_codex(self):
        """F5: Codex is opt-in; default backends are Antigravity and Claude."""
        for rel in ("modules/review/config.py", "modules/providers/author.py"):
            text = read(rel)
            self.assertIn("'[\"antigravity\",\"claude\"]'", text, rel)
        self.assertIn(".github/gaffer.yml", read(".github/workflows/review.yml"))

    def test_caller_templates_do_not_use_secrets_inherit(self):
        """S3: Callers should pass CLAUDE_CODE_OAUTH_TOKEN explicitly, never secrets: inherit."""
        for rel in (".github/workflows/self-review.yml", "README.md", "docs/onboarding.md"):
            text = read(rel)
            self.assertNotRegex(text, r"(?m)^\s*secrets:\s*inherit\b", rel)
            self.assertIn("CLAUDE_CODE_OAUTH_TOKEN:", text, rel)

    def test_self_review_marks_modules_high_risk(self):
        """S2: gaffer's own modules/* (including prompt-base.md) are high risk."""
        text = read(".github/workflows/self-review.yml")
        self.assertIn("modules/*", text)
        default_tier = read("modules/review/default-tier.sh")
        self.assertNotIn("agy_gate.py", default_tier)

    def test_provider_actions_expose_reason_output(self):
        """S4: Each provider action reports a human-readable failure reason."""
        for rel in (
            "actions/review-antigravity/action.yml",
            "actions/review-codex/action.yml",
            "actions/review-claude/action.yml",
        ):
            text = read(rel)
            self.assertRegex(text, r"(?m)^\s+reason:\s*$", rel)

    def test_local_review_jobs_guard_same_repo(self):
        """Self-hosted Mac runner jobs must only run on same-repo PRs (including claude/fallback_claude runs-on)."""
        text = read(".github/workflows/review.yml")
        self.assertGreaterEqual(text.count("needs.context.outputs.same_repo == 'true'"), 5)
        self.assertEqual(
            text.count(
                "needs.context.outputs.same_repo == 'true' && (inputs.claude_runner || vars.CLAUDE_RUNNER || vars.REVIEW_RUNNER) || '\"ubuntu-latest\"'"
            ),
            2,
        )

    def test_repo_gaffer_yml_is_valid(self):
        """gaffer's own .github/gaffer.yml parses cleanly under strict config validation."""
        import sys
        sys.path.insert(0, os.path.join(ROOT, "modules"))
        from gaffer_yml import parse_gaffer_yml
        cfg = parse_gaffer_yml(read(".github/gaffer.yml"))
        self.assertEqual(cfg["review"]["backends"], ["claude"])

    def test_runner_docs_use_runsvc_and_launchdaemon_env(self):
        """F3: Headless macOS runner docs must use runsvc.sh, copy .path after config.sh, and set HOME/ACTIONS_RUNNER_SVC."""
        text = read("docs/onboarding.md")
        self.assertIn("runsvc.sh", text)
        self.assertIn("<key>HOME</key><string>/Users/ci</string>", text)
        self.assertIn("<key>ACTIONS_RUNNER_SVC</key><string>1</string>", text)
        self.assertLess(text.index("./config.sh"), text.index("cp /Users/ci/actions-runner/.path"))

    def test_prepare_exports_head_before_config_validation(self):
        """F8: Prepare must export head before parsing .github/gaffer.yml so errors report on commit status."""
        text = read("actions/review-prepare/action.yml")
        self.assertLess(text.index('echo "head=$pr_head"'), text.index("modules/review/config.py"))

    def test_local_claude_runner_is_locked_down_and_verdict_defaults_model_none(self):
        """F1: Both review-claude and steward-claude enforce checkout confinement via claude_gate.py + tool globs."""
        for rel in ("actions/review-claude/action.yml", "actions/steward-claude/action.yml"):
            action = read(rel)
            for flag in (
                "claude_gate.py",
                "Read(./**),Grep(./**),Glob(./**)",
                "Bash(git * --output*)",
                "--settings",
                "--permission-mode dontAsk",
                "--setting-sources user",
                "--strict-mcp-config",
                "--disable-slash-commands",
                "--no-session-persistence",
                'RUNNER_ENVIRONMENT:-',
            ):
                self.assertIn(flag, action, f"{rel} missing {flag}")
        wf = read(".github/workflows/review.yml")
        self.assertIn("allowed_bots: 'dependabot[bot]'", read("actions/review-claude/action.yml"))
        self.assertIn("same_repo: ${{ needs.context.outputs.same_repo }}", wf)
        self.assertIn("github_token: ${{ steps.avail.outputs.mode == 'action' && github.token || '' }}", wf)
        self.assertIn("'none'", wf)
        self.assertIn("Dependabot PR has no Actions secrets", wf)
        self.assertEqual(wf.count('elif [ "$EVENT_NAME" = "pull_request" ] && [ "$SAME_REPO" != "true" ]; then'), 2)
        self.assertIn("'not enabled'", wf)
        self.assertIn("'fork PR (self-hosted skipped)'", wf)

    def test_github_app_token_action_is_sha_pinned_and_never_passed_to_model_jobs(self):
        """GitHub App identity mints least-privilege tokens via SHA-pinned action, falls back on error, and never leaks keys to model jobs."""
        action = read("actions/github-token/action.yml")
        self.assertRegex(action, r"actions/create-github-app-token@[0-9a-f]{40}")
        self.assertIn("continue-on-error: true", action)
        self.assertIn("permission-contents:", action)
        self.assertIn("permission-issues:", action)
        self.assertIn("permission-pull-requests:", action)
        self.assertIn("permission-statuses:", action)
        self.assertIn("permission-actions:", action)
        # Verify AI model jobs in review.yml and steward.yml do not reference GAFFER_APP_PRIVATE_KEY.
        review_wf = read(".github/workflows/review.yml")
        model_slice = review_wf[review_wf.index("\n  antigravity:"):review_wf.index("\n  report:")]
        self.assertNotIn("GAFFER_APP_PRIVATE_KEY", model_slice)
        steward_wf = read(".github/workflows/steward.yml")
        steward_model_slice = steward_wf[steward_wf.index("\n  antigravity:"):steward_wf.index("\n  publish:")]
        self.assertNotIn("GAFFER_APP_PRIVATE_KEY", steward_model_slice)

    def test_prepare_failure_step_has_gh_token(self):
        """F2: Report prepare failure step must define GH_TOKEN so prepare failures post commit status."""
        review_wf = read(".github/workflows/review.yml")
        step_idx = review_wf.index("- name: Report prepare failure on commit status")
        next_job_idx = review_wf.index("\n  antigravity:", step_idx)
        step_block = review_wf[step_idx:next_job_idx]
        self.assertIn("GH_TOKEN:", step_block)
        self.assertIn("github.token", step_block)

    def test_dependabot_merge_and_codeql_workflows_are_hardened(self):
        """Dependabot merge uses read-only GITHUB_TOKEN, no PR checkout, ubuntu-latest default, separate merge App, and CodeQL pins SHA refs."""
        dep = read(".github/workflows/dependabot-merge.yml")
        self.assertNotIn("actions/checkout", dep)
        self.assertNotIn("secrets: inherit", dep)
        self.assertNotIn("vars.REVIEW_RUNNER", dep)
        self.assertNotIn("GAFFER_APP_PRIVATE_KEY", dep)
        self.assertIn("DEPENDABOT_APP_PRIVATE_KEY", dep)
        self.assertIn("permission_workflows: write", dep)
        self.assertIn("actions/dependabot-merge@v0", dep)

        codeql = read(".github/workflows/codeql.yml")
        self.assertRegex(codeql, r"github/codeql-action/init@[0-9a-f]{40}")
        self.assertRegex(codeql, r"github/codeql-action/analyze@[0-9a-f]{40}")

    def test_release_script_pins_every_workflow_internal_action_ref(self):
        """F1: scripts/release.sh must pin meseer/gaffer/actions/* in EVERY workflow file, leaving zero @v0."""
        import shutil
        import subprocess
        import tempfile

        with tempfile.TemporaryDirectory() as tmp:
            repo = os.path.join(tmp, "repo")
            os.makedirs(repo)
            subprocess.run(["git", "init", "-q", repo], check=True)
            subprocess.run(["git", "-C", repo, "config", "user.email", "test@example.com"], check=True)
            subprocess.run(["git", "-C", repo, "config", "user.name", "Test"], check=True)
            shutil.copytree(os.path.join(ROOT, ".github", "workflows"), os.path.join(repo, ".github", "workflows"))
            os.makedirs(os.path.join(repo, "scripts"), exist_ok=True)
            shutil.copy2(os.path.join(ROOT, "scripts", "release.sh"), os.path.join(repo, "scripts", "release.sh"))
            subprocess.run(["git", "-C", repo, "add", "."], check=True)
            subprocess.run(["git", "-C", repo, "commit", "-q", "-m", "init"], check=True)

            subprocess.run([os.path.join(repo, "scripts", "release.sh"), "v0.9.9-rc1"], cwd=repo, check=True)

            wf_files = sorted(os.listdir(os.path.join(ROOT, ".github", "workflows")))
            checked_refs = 0
            for name in wf_files:
                if not name.endswith(".yml"):
                    continue
                content = subprocess.check_output(
                    ["git", "-C", repo, "show", f"v0.9.9-rc1:.github/workflows/{name}"],
                    text=True,
                )
                for match in re.finditer(r"meseer/gaffer/actions/[a-z0-9_-]+@([^\s\"']+)", content):
                    checked_refs += 1
                    self.assertEqual(match.group(1), "v0.9.9-rc1", f"{name}: unpinned ref {match.group(0)}")
            self.assertGreater(checked_refs, 0)

    def test_all_python_modules_declare_future_annotations(self):
        """F4: Every Python file in modules/ parses and imports cleanly on macOS Python 3.9."""
        for dirpath, _, filenames in os.walk(os.path.join(ROOT, "modules")):
            for name in filenames:
                if not name.endswith(".py"):
                    continue
                path = os.path.join(dirpath, name)
                with open(path) as f:
                    text = f.read()
                self.assertIn("from __future__ import annotations", text, path)
                ast.parse(text, filename=path, feature_version=(3, 9))

    def test_avatar_catalog_is_in_sync_across_assets_python_and_go(self):
        """Avatar slugs stay synchronized across assets/avatars/, render.py, gaffer_yml.py, and doctor.go."""
        import sys
        sys.path.insert(0, os.path.join(ROOT, "modules"))
        sys.path.insert(0, os.path.join(ROOT, "modules", "review"))
        import gaffer_yml
        import render

        asset_slugs = {
            os.path.splitext(name)[0]
            for name in os.listdir(os.path.join(ROOT, "assets", "avatars"))
            if name.endswith(".jpg")
        }
        self.assertEqual(set(render.AVATARS), asset_slugs)
        expected_valid = asset_slugs | {"off", "by-model", "random"}
        self.assertEqual(gaffer_yml.VALID_AVATARS, expected_valid)

        doctor_go = read("internal/cli/doctor.go")
        for slug in expected_valid:
            self.assertIn(f'"{slug}": true', doctor_go)

    def test_agents_md_and_adr_documentation_contracts(self):
        """Every CLAUDE.md points to @AGENTS.md, every AGENTS.md fits under Antigravity's 24 KB limit, and all ADRs are indexed."""
        skip_dirs = {".git", ".review-context", "node_modules", "__pycache__"}
        agents_found = []
        claude_found = []
        for dirpath, dirnames, filenames in os.walk(ROOT):
            dirnames[:] = [d for d in dirnames if d not in skip_dirs]
            for name in filenames:
                rel = os.path.relpath(os.path.join(dirpath, name), ROOT)
                if name == "AGENTS.md":
                    agents_found.append(rel)
                    self.assertLess(
                        os.path.getsize(os.path.join(dirpath, name)),
                        24000,
                        f"{rel} exceeds 24,000-byte Antigravity limit",
                    )
                    claude_rel = os.path.join(os.path.dirname(rel), "CLAUDE.md") if os.path.dirname(rel) else "CLAUDE.md"
                    self.assertTrue(os.path.isfile(os.path.join(ROOT, claude_rel)), f"missing {claude_rel} beside {rel}")
                elif name == "CLAUDE.md":
                    claude_found.append(rel)
                    self.assertEqual(read(rel).strip(), "@AGENTS.md", f"{rel} must hold only @AGENTS.md")

        self.assertIn("AGENTS.md", agents_found)
        self.assertIn("internal/AGENTS.md", agents_found)
        self.assertIn("modules/AGENTS.md", agents_found)
        self.assertEqual(len(agents_found), len(claude_found))

        adr_dir = os.path.join(ROOT, "docs", "adr")
        adr_index = read("docs/adr/README.md")
        adr_files = sorted(
            name for name in os.listdir(adr_dir)
            if re.match(r"^\d{4}-.*\.md$", name)
        )
        self.assertGreaterEqual(len(adr_files), 7)
        for name in adr_files:
            self.assertIn(name, adr_index, f"{name} missing from docs/adr/README.md")

        self.assertIn("docs/adr/*.md", read(".github/workflows/self-review.yml"))


if __name__ == "__main__":
    unittest.main()
