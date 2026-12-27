#!/usr/bin/env python3
"""Merge Dependabot's minor and patch PRs once review and all checks are green.

Every open Dependabot PR is inspected on each run, so a missed workflow trigger is
caught by the next run or scheduled sweep. A PR merges only when every condition holds:

- Dependabot opened it (`app/dependabot`) and authored every commit on it (`dependabot[bot]`).
  Once a person pushes a fix, that person merges it.
- Every bump in the commit messages is a minor or patch version (0.x minor bumps
  auto-merge by default once review and all checks pass; set
  `dependabot.zero_minor_auto_merge: false` in `.github/gaffer.yml` or pass
  `--allow-zero-minor false` to hold 0.x minor bumps for a human). Messages with no
  readable version pair are rejected.
- The configured review status context (default `review`) is `SUCCESS`, and every other
  status/check on the head commit completed green (`SUCCESS`, `SKIPPED`, or `NEUTRAL`).
- GitHub reports the PR `MERGEABLE`, open, non-draft, and targeting `base_branch`.

Optional `extra_rules` (JSON array via `EXTRA_RULES_JSON` or `--rules`) let repositories
auto-merge specific bot-maintained PRs (e.g. seed-sync branches) under strict rules:
exact branch match, every commit authored exclusively by `commit_author`, and changed
files strictly a non-empty subset of `allowed_files`.

Everything is read with `GH_TOKEN` (read-only `GITHUB_TOKEN`). Only `gh pr merge` uses
`MERGE_TOKEN` (fine-grained PAT or GitHub App token with Contents, Pull requests, and
Workflows write permissions), squash-merged with `--match-head-commit` so a push that
lands mid-run is never merged unreviewed.

Usage:
    merge.py [--dry-run] [--base-branch main] [--status-context review] [--rules FILE] [PR ...]
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import re
import subprocess
import sys
from typing import Any
from urllib.parse import quote

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))
import gaffer_yml  # noqa: E402

DEPENDABOT_PR = "app/dependabot"
DEPENDABOT_COMMIT = "dependabot[bot]"
GREEN = frozenset({"SUCCESS", "SKIPPED", "NEUTRAL"})

FIELDS = (
    "number,title,state,isDraft,isCrossRepository,baseRefName,headRefName,author,"
    "headRefOid,mergeable,commits,files,statusCheckRollup"
)

# Any Dependabot update line (excluding group summary headers like "Bumps the actions group ...").
UPDATE_HEADER = re.compile(
    r"^\s*(?:Updates|Bumps)\s+(?!the\s+.+?\s+group\b)(.+)$",
    re.M,
)
FROM_TO = re.compile(r"\bfrom\s+(\S+)\s+to\s+(\S+)")
# Strict version token: e.g. 1.2.3, v1.2.3, 5.0.2-beta.1, or bare major 4 (not ^1.0, release-3, or commit SHA).
STRICT_VERSION = re.compile(r"^v?\d+(?:\.\d+){0,3}(?:[-+][A-Za-z0-9._-]+)?$")
COMMIT_HASH = re.compile(r"^[0-9a-fA-F]{7,40}$")


def parse_extra_rules(raw: str, base_branch: str = "main") -> list[dict[str, Any]]:
    """Parse and strictly validate optional extra auto-merge rules JSON."""
    text = raw.strip()
    if not text:
        return []
    try:
        parsed = json.loads(text)
    except json.JSONDecodeError as exc:
        raise ValueError(f"invalid extra_rules JSON: {exc}") from exc
    if not isinstance(parsed, list):
        raise ValueError("extra_rules must be a JSON array")

    rules: list[dict[str, Any]] = []
    seen_branches: set[str] = set()
    for idx, item in enumerate(parsed):
        if not isinstance(item, dict):
            raise ValueError(f"extra_rules[{idx}] must be an object")
        branch = item.get("branch")
        author = item.get("commit_author")
        pr_author = item.get("pr_author", "")
        allowed = item.get("allowed_files")
        body = item.get("body", "")
        if not isinstance(branch, str) or not branch.strip():
            raise ValueError(f"extra_rules[{idx}].branch must be a non-empty string")
        branch = branch.strip()
        if branch == base_branch:
            raise ValueError(f"extra_rules[{idx}].branch cannot equal base branch {base_branch!r}")
        if branch in seen_branches:
            raise ValueError(f"duplicate extra_rules branch {branch!r}")
        seen_branches.add(branch)
        if not isinstance(author, str) or not author.strip():
            raise ValueError(f"extra_rules[{idx}].commit_author must be a non-empty string")
        if not isinstance(pr_author, str):
            raise ValueError(f"extra_rules[{idx}].pr_author must be a string")
        if not isinstance(allowed, list) or not allowed or not all(isinstance(p, str) and p.strip() for p in allowed):
            raise ValueError(f"extra_rules[{idx}].allowed_files must be a non-empty list of file paths")
        if not isinstance(body, str):
            raise ValueError(f"extra_rules[{idx}].body must be a string")
        rules.append({
            "branch": branch,
            "commit_author": author.strip(),
            "pr_author": pr_author.strip(),
            "allowed_files": tuple(p.strip() for p in allowed),
            "body": body.strip(),
        })
    return rules


def major_line(version: str, *, allow_zero_minor: bool = True) -> tuple[int, ...] | None:
    """Return the breaking-change version prefix: (major,), or (0, minor) when 0.x minors are held.

    Rejects commit hashes, range prefixes (^, ~), and non-numeric labels (release-3).
    """
    token = version.strip().strip("`")
    if COMMIT_HASH.fullmatch(token):
        return None
    if not STRICT_VERSION.fullmatch(token):
        return None
    core = token.lstrip("v").split("-")[0].split("+")[0]
    parts = core.split(".")
    if not parts or not all(p.isdigit() for p in parts):
        return None
    major = int(parts[0])
    if major == 0 and not allow_zero_minor:
        return (0, int(parts[1]) if len(parts) > 1 else 0)
    return (major,)


def bump_problem(messages: list[str], *, allow_zero_minor: bool = True) -> str | None:
    """Return why commit messages hold the PR for a human, or None if all minor/patch."""
    text = "\n".join(messages)
    if "update-type: version-update:semver-major" in text:
        return "a major version bump"
    lines = UPDATE_HEADER.findall(text)
    if not lines:
        return "no version change it could read"
    for line in lines:
        m = FROM_TO.search(line)
        if not m:
            return f"an update line it could not read ({line.strip()})"
        old = m.group(1).rstrip(".,;:")
        new = m.group(2).rstrip(".,;:")
        a = major_line(old, allow_zero_minor=allow_zero_minor)
        b = major_line(new, allow_zero_minor=allow_zero_minor)
        if a is None or b is None:
            return f"a version it could not read ({old} to {new})"
        if a != b:
            return f"a major version bump ({old} to {new})"
    return None


def check_problem(rollup: list[dict[str, Any]], status_context: str = "review") -> str | None:
    """Return why checks on the head commit are not all green yet, or None."""
    if status_context:
        review = [
            c for c in rollup
            if c.get("__typename") == "StatusContext" and c.get("context") == status_context
        ]
        if not review:
            return f"no {status_context} status yet"
        for item in review:
            if item.get("state") != "SUCCESS":
                return f"{status_context} is {(item.get('state') or '?').lower()}"
    elif not rollup:
        return "no checks reported yet"

    for c in rollup:
        if c.get("__typename") == "StatusContext":
            if c.get("state") != "SUCCESS":
                return f"{c.get('context')} is {(c.get('state') or '?').lower()}"
        else:
            name = f"{c.get('workflowName') or '?'} / {c.get('name') or '?'}"
            if c.get("status") != "COMPLETED":
                return f"{name} has not finished"
            if c.get("conclusion") not in GREEN:
                return f"{name} is {(c.get('conclusion') or '?').lower()}"
    return None


def match_extra_rule(pr: dict[str, Any], extra_rules: list[dict[str, Any]]) -> dict[str, Any] | None:
    head = pr.get("headRefName")
    for rule in extra_rules:
        if head == rule["branch"]:
            return rule
    return None


def extra_rule_problem(pr: dict[str, Any], rule: dict[str, Any]) -> str | None:
    """Verify PR author (if pinned), every commit, and every changed file match the extra rule."""
    if rule.get("pr_author"):
        author_login = (pr.get("author") or {}).get("login")
        if author_login != rule["pr_author"]:
            return f"PR author {author_login!r} does not match required {rule['pr_author']!r}"
    commits = pr.get("commits") or []
    if not commits:
        return "it has no commits"
    expected_author = rule["commit_author"]
    for commit in commits:
        authors = [a.get("login") for a in (commit.get("authors") or [])]
        if authors != [expected_author]:
            return f"commit {commit['oid'][:7]} is not authored exclusively by {expected_author}"
    paths = sorted(f.get("path") for f in (pr.get("files") or []) if f.get("path"))
    allowed = set(rule["allowed_files"])
    others = [p for p in paths if p not in allowed]
    if not paths or others:
        return f"it changes {', '.join(others) or 'nothing'}, outside allowed files"
    return None


def verdict(
    pr: dict[str, Any],
    *,
    base_branch: str = "main",
    status_context: str = "review",
    extra_rules: list[dict[str, Any]] | None = None,
    allow_zero_minor: bool = True,
) -> str | None:
    """Return why this PR waits, or None when it is ready to merge."""
    if pr.get("state") != "OPEN":
        return f"it is {(pr.get('state') or '?').lower()}"
    if pr.get("isCrossRepository") is not False:
        return "it is from a fork (cross-repository)"
    rule = match_extra_rule(pr, extra_rules or [])
    author_login = (pr.get("author") or {}).get("login")
    if rule is None and author_login != DEPENDABOT_PR:
        return "Dependabot did not open it"
    if pr.get("isDraft"):
        return "it is a draft"
    if pr.get("baseRefName") != base_branch:
        return f"it targets {pr.get('baseRefName')}"

    commits = pr.get("commits") or []
    if not commits:
        return "it has no commits"

    if rule is not None:
        problem = extra_rule_problem(pr, rule)
        if problem:
            return problem
    else:
        for commit in commits:
            authors = [a.get("login") for a in (commit.get("authors") or [])]
            if authors != [DEPENDABOT_COMMIT]:
                return f"commit {commit['oid'][:7]} is not Dependabot's"
        problem = bump_problem(
            [c.get("messageBody", "") for c in commits],
            allow_zero_minor=allow_zero_minor,
        )
        if problem:
            return f"it holds {problem}"

    problem = check_problem(pr.get("statusCheckRollup") or [], status_context=status_context)
    if problem:
        return problem
    if pr.get("mergeable") != "MERGEABLE":
        return f"GitHub reports it {(pr.get('mergeable') or 'unknown').lower()}"
    return None


def updates(messages: list[str]) -> list[str]:
    """Extract `Updates/Bumps x from A to B` lines for the squash merge commit body."""
    lines: list[str] = []
    for text in messages:
        for line in text.splitlines():
            m = re.match(
                r"(?:Updates|Bumps) \[?`?([^`\]]+)`?\]?(?:\([^)]*\))? from (\S+) to (\S+?)\.?$",
                line,
            )
            if m and not m.group(1).startswith("the "):
                lines.append(f"- {m.group(1)} {m.group(2)} to {m.group(3)}")
    return list(dict.fromkeys(lines))


def merge_body(pr: dict[str, Any], extra_rules: list[dict[str, Any]] | None = None) -> str:
    rule = match_extra_rule(pr, extra_rules or [])
    if rule is not None:
        if rule.get("body"):
            return rule["body"]
        return (
            f"Automated update from {rule['branch']}, merged by the Dependabot merge "
            "workflow once review and every check were green."
        )
    bumps = updates([c.get("messageBody", "") for c in (pr.get("commits") or [])])
    return "\n".join([
        "Dependabot's update, merged by the Dependabot merge workflow once review and "
        "every check were green: minor and patch versions only.",
        "",
        *bumps,
    ]).rstrip()


def gh(*args: str, token: str | None = None) -> str:
    env = {**os.environ, "GH_TOKEN": token} if token else None
    return subprocess.run(
        ["gh", *args], check=True, capture_output=True, text=True, env=env
    ).stdout


def resolve_allow_zero_minor(explicit: str, *, base_branch: str, repo: str = "") -> bool:
    """Resolve whether 0.x minor bumps auto-merge: explicit flag/env -> .github/gaffer.yml -> True."""
    raw = (explicit or "").strip().lower()
    if raw == "true":
        return True
    if raw == "false":
        return False
    if raw not in ("", "auto"):
        raise ValueError(f"invalid allow_zero_minor value {explicit!r} (expected true, false, or auto)")
    if not repo:
        return True
    endpoint = f"repos/{repo}/contents/.github/gaffer.yml?ref={quote(base_branch, safe='')}"
    try:
        encoded = gh("api", endpoint, "--jq", ".content")
    except subprocess.CalledProcessError as exc:
        stderr = (exc.stderr or "").lower()
        if "404" in stderr or "not found" in stderr:
            return True
        raise RuntimeError(f"could not read .github/gaffer.yml from {base_branch}: {exc.stderr.strip()}") from exc
    content = base64.b64decode(encoded.strip()).decode("utf-8")
    parsed = gaffer_yml.parse_gaffer_yml(content)
    setting = parsed.get("dependabot", {}).get("zero_minor_auto_merge")
    if setting == "false":
        return False
    return True


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Auto-merge green minor/patch Dependabot PRs.")
    p.add_argument("--dry-run", action="store_true", help="Print verdicts without merging")
    p.add_argument(
        "--base-branch",
        default=os.environ.get("BASE_BRANCH", "main") or "main",
        help="Target base branch (default: main)",
    )
    p.add_argument(
        "--status-context",
        default=os.environ.get("STATUS_CONTEXT", "review"),
        help="Required commit status context (default: review; pass '' to disable)",
    )
    p.add_argument(
        "--allow-zero-minor",
        default=os.environ.get("ALLOW_ZERO_MINOR", ""),
        help="Auto-merge 0.x minor bumps: true, false, or auto (reads .github/gaffer.yml; default true)",
    )
    p.add_argument(
        "--rules",
        default="",
        help="Optional path to JSON file defining extra auto-merge rules",
    )
    p.add_argument("numbers", nargs="*", help="Specific PR numbers to inspect")
    return p


def main(argv: list[str]) -> int:
    args = build_parser().parse_args(argv)
    rules_raw = os.environ.get("EXTRA_RULES_JSON", "")
    if args.rules:
        with open(args.rules, encoding="utf-8") as f:
            rules_raw = f.read()
    try:
        extra_rules = parse_extra_rules(rules_raw, base_branch=args.base_branch)
    except ValueError as exc:
        print(f"::error::{exc}")
        return 1
    try:
        allow_zero_minor = resolve_allow_zero_minor(
            args.allow_zero_minor,
            base_branch=args.base_branch,
            repo=os.environ.get("GH_REPO", "").strip(),
        )
    except (ValueError, RuntimeError) as exc:
        print(f"::error::{exc}")
        return 1

    merge_token = os.environ.get("MERGE_TOKEN", "")
    if not args.dry_run and not merge_token:
        print(
            "::error::MERGE_TOKEN is empty: configure DEPENDABOT_MERGE_TOKEN (in both "
            "Actions and Dependabot secrets) or a dedicated merge GitHub App via "
            "DEPENDABOT_APP_ID + DEPENDABOT_APP_PRIVATE_KEY."
        )
        return 1

    numbers = list(args.numbers)
    if not numbers:
        listed = json.loads(
            gh("pr", "list", "--author", DEPENDABOT_PR, "--state", "open", "--json", "number", "--limit", "100")
        )
        seen: set[str] = set()
        for item in listed:
            n = str(item["number"])
            if n not in seen:
                seen.add(n)
                numbers.append(n)
        for rule in extra_rules:
            extra_prs = json.loads(
                gh(
                    "pr",
                    "list",
                    "--head",
                    rule["branch"],
                    "--base",
                    args.base_branch,
                    "--state",
                    "open",
                    "--json",
                    "number",
                    "--limit",
                    "10",
                )
            )
            for item in extra_prs:
                n = str(item["number"])
                if n not in seen:
                    seen.add(n)
                    numbers.append(n)

    failed = False
    for number in numbers:
        try:
            pr = json.loads(gh("pr", "view", number, "--json", FIELDS))
        except subprocess.CalledProcessError as exc:
            print(f"::error::#{number} could not be read: {exc.stderr.strip()}")
            failed = True
            continue
        reason = verdict(
            pr,
            base_branch=args.base_branch,
            status_context=args.status_context,
            extra_rules=extra_rules,
            allow_zero_minor=allow_zero_minor,
        )
        if reason:
            print(f"#{pr['number']} waits: {reason}")
            continue
        if args.dry_run:
            print(f"#{pr['number']} would merge")
            continue
        try:
            gh(
                "pr",
                "merge",
                number,
                "--squash",
                "--match-head-commit",
                pr["headRefOid"],
                "--subject",
                f"{pr['title']} (#{pr['number']})",
                "--body",
                merge_body(pr, extra_rules=extra_rules),
                token=merge_token,
            )
        except subprocess.CalledProcessError as exc:
            print(f"::error::#{pr['number']} did not merge: {exc.stderr.strip()}")
            failed = True
            continue
        print(f"#{pr['number']} merged")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
