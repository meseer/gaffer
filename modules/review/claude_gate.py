#!/usr/bin/env python3
"""PreToolUse read-only & checkout-confinement gate for Claude Code sessions.

Shared by both `actions/review-claude` and `actions/steward-claude` (in both
OAuth-token Actions mode and native local self-hosted runner mode) as defense in
depth alongside `--allowedTools` and `--disallowedTools`.

Confines `Read`, `Grep`, `Glob`, and read-only `Bash` (`git diff/log/show/blame`,
plus `wc` when `--allow-wc` is passed for steward) strictly inside the repository
checkout (`GAFFER_CHECKOUT_ROOT` / `cwd`), blocking:
  - reading files or symlinks outside the checkout (e.g. `/Users/ci/...` or `../`)
  - writing files via `git diff --output=...`
  - reading arbitrary files via `git diff --no-index ...`
  - overriding git config/dirs via `-c`, `-C`, `--git-dir`, `--work-tree`, `--ext-diff`, `--exec`, `--textconv`
  - shell metacharacters / command chaining (`;`, `|`, `&`, `>`, `<`, `` ` ``, `$()`, etc.)
"""

from __future__ import annotations

import argparse
import json
import os
import shlex
import sys

_HERE = os.path.dirname(os.path.abspath(__file__))
if _HERE not in sys.path:
    sys.path.insert(0, _HERE)

import agy_gate  # noqa: E402

FORBIDDEN_GIT_PREFIXES = agy_gate.FORBIDDEN_GIT_PREFIXES + (
    "--git-dir",
    "--work-tree",
    "--no-index",
)
WC_FLAGS = frozenset({"-l", "-w", "-c", "-m", "-L"})


def _deny(reason: str) -> dict:
    return {
        "hookSpecificOutput": {
            "hookEventName": "PreToolUse",
            "permissionDecision": "deny",
            "permissionDecisionReason": reason,
        }
    }


def _within_root(path_str: str, root: str) -> bool:
    if not path_str:
        return False
    candidate = path_str if os.path.isabs(path_str) else os.path.join(root, path_str)
    real_root = os.path.realpath(root)
    real_path = os.path.realpath(candidate)
    return real_path == real_root or real_path.startswith(real_root + os.sep)


def _has_parent_traversal(pattern: str) -> bool:
    if os.path.isabs(pattern):
        return True
    parts = pattern.replace("\\", "/").split("/")
    return ".." in parts


def _evaluate_bash(cmd: str, root: str, allow_wc: bool) -> dict | None:
    cmd = (cmd or "").strip()
    if not cmd or agy_gate.SHELL_META.search(cmd):
        return _deny("Only single read-only git commands without shell metacharacters are allowed.")
    try:
        tokens = shlex.split(cmd)
    except ValueError:
        return _deny("Malformed shell command.")
    if not tokens:
        return _deny("Empty shell command.")

    if tokens[0] == "git":
        if len(tokens) < 2 or tokens[1] not in agy_gate.ALLOWED_GIT_SUBCOMMANDS:
            return _deny("Only read-only git subcommands (diff, log, show, blame) are allowed.")
        for tok in tokens[2:]:
            if (
                tok in ("-c", "-C")
                or (tok.startswith("-c") and len(tok) > 2)
                or (tok.startswith("-C") and len(tok) > 2)
                or tok.startswith(FORBIDDEN_GIT_PREFIXES)
            ):
                return _deny(f"Git option {tok!r} is not allowed in read-only review.")
            if tok != "--" and not tok.startswith("-"):
                # Reject absolute paths or parent traversal (e.g. ../other-repo) in pathspecs/args.
                # Note: revspecs like `main..HEAD` or `HEAD~1..HEAD` contain `..` inside a segment, not as a path segment.
                if os.path.isabs(tok) or _has_parent_traversal(tok):
                    return _deny(f"Path outside repository checkout is not allowed: {tok!r}.")
                # If it names an existing local path (e.g. a symlink inside the repo), verify its target stays inside root.
                candidate = os.path.join(root, tok)
                if os.path.lexists(candidate) and not _within_root(tok, root):
                    return _deny(f"Symlink target outside repository checkout is not allowed: {tok!r}.")
        return {}

    if allow_wc and tokens[0] == "wc":
        if len(tokens) < 2:
            return _deny("wc requires at least one file path inside the checkout.")
        has_file = False
        for tok in tokens[1:]:
            if tok.startswith("-"):
                # Allow combined short flags like -lw or single known flags.
                if tok in WC_FLAGS or (len(tok) > 1 and not tok.startswith("--") and all("-" + ch in WC_FLAGS for ch in tok[1:])):
                    continue
                return _deny(f"wc option {tok!r} is not allowed.")
            has_file = True
            if not _within_root(tok, root):
                return _deny(f"wc path outside repository checkout is not allowed: {tok!r}.")
        if not has_file:
            return _deny("wc requires at least one file path inside the checkout.")
        return {}

    return _deny(f"Command {tokens[0]!r} is not allowed in read-only review.")


def evaluate(payload: dict, *, root: str | None = None, allow_wc: bool = False) -> dict:
    name = payload.get("tool_name") or ""
    tool_input = payload.get("tool_input") or {}
    if not isinstance(tool_input, dict):
        return _deny("Malformed tool_input.")

    checkout_root = os.path.realpath(root or os.environ.get("GAFFER_CHECKOUT_ROOT") or payload.get("cwd") or os.getcwd())

    if name == "StructuredOutput":
        return {}

    if name == "Read":
        path = tool_input.get("file_path") or tool_input.get("path") or ""
        if not isinstance(path, str) or not _within_root(path, checkout_root):
            return _deny(f"Read is confined to the repository checkout ({checkout_root}).")
        return {}

    if name == "Grep":
        path = tool_input.get("path")
        if path is not None:
            if not isinstance(path, str) or not _within_root(path, checkout_root):
                return _deny(f"Grep path is confined to the repository checkout ({checkout_root}).")
        return {}

    if name == "Glob":
        path = tool_input.get("path")
        if path is not None:
            if not isinstance(path, str) or not _within_root(path, checkout_root):
                return _deny(f"Glob path is confined to the repository checkout ({checkout_root}).")
        pattern = tool_input.get("pattern") or ""
        if isinstance(pattern, str) and _has_parent_traversal(pattern):
            return _deny("Glob pattern must stay within the repository checkout.")
        return {}

    if name == "Bash":
        cmd = tool_input.get("command") or ""
        if not isinstance(cmd, str):
            return _deny("Malformed Bash command.")
        return _evaluate_bash(cmd, checkout_root, allow_wc=allow_wc)

    return _deny(f"Tool {name!r} is not allowed in read-only review.")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--root", default="")
    parser.add_argument("--allow-wc", action="store_true")
    args = parser.parse_args(argv)

    try:
        data = json.load(sys.stdin)
    except ValueError:
        print(json.dumps(_deny("Malformed hook payload.")))
        return 0
    if not isinstance(data, dict):
        print(json.dumps(_deny("Malformed hook payload.")))
        return 0
    out = evaluate(data, root=args.root or None, allow_wc=args.allow_wc)
    if out:
        print(json.dumps(out))
    return 0


if __name__ == "__main__":
    sys.exit(main())
