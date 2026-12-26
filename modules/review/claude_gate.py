#!/usr/bin/env python3
"""PreToolUse read-only & checkout-confinement gate for Claude Code sessions.

Shared by both `actions/review-claude` and `actions/steward-claude` (in both
OAuth-token Actions mode and native local self-hosted runner mode) as defense in
depth alongside `--allowedTools` and `--disallowedTools`.

Confines `Read`, `Grep`, `Glob`, and allowlisted read-only `Bash` commands
(`git diff/log/show/blame` via `agy_gate.validate_readonly_git`, plus `wc` when
`--allow-wc` is passed for steward) strictly inside the repository checkout.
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

WC_FLAGS = frozenset({"-l", "-w", "-c", "-m", "-L"})


def _deny(reason: str) -> dict:
    return {
        "hookSpecificOutput": {
            "hookEventName": "PreToolUse",
            "permissionDecision": "deny",
            "permissionDecisionReason": reason,
        }
    }


def _evaluate_bash(cmd: str, root: str, allow_wc: bool) -> dict:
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
        err = agy_gate.validate_readonly_git(tokens, root=root)
        return _deny(err) if err else {}

    if allow_wc and tokens[0] == "wc":
        if len(tokens) < 2:
            return _deny("wc requires at least one file path inside the checkout.")
        has_file = False
        for tok in tokens[1:]:
            if tok.startswith("-"):
                if tok in WC_FLAGS or (len(tok) > 1 and not tok.startswith("--") and all("-" + ch in WC_FLAGS for ch in tok[1:])):
                    continue
                return _deny(f"wc option {tok!r} is not allowed.")
            has_file = True
            if not agy_gate.within_root(tok, root):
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
        if not isinstance(path, str) or not agy_gate.within_root(path, checkout_root):
            return _deny(f"Read is confined to the repository checkout ({checkout_root}).")
        return {}

    if name == "Grep":
        path = tool_input.get("path")
        if path is not None:
            if not isinstance(path, str) or not agy_gate.within_root(path, checkout_root):
                return _deny(f"Grep path is confined to the repository checkout ({checkout_root}).")
        return {}

    if name == "Glob":
        path = tool_input.get("path")
        if path is not None:
            if not isinstance(path, str) or not agy_gate.within_root(path, checkout_root):
                return _deny(f"Glob path is confined to the repository checkout ({checkout_root}).")
        pattern = tool_input.get("pattern") or ""
        if isinstance(pattern, str) and agy_gate.has_parent_traversal(pattern):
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
