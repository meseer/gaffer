#!/usr/bin/env python3
"""PreToolUse read-only gate for Antigravity (`agy`) review sessions.

Reads a hook payload JSON on stdin and prints {"decision": "allow"} or
{"decision": "deny", "reason": "..."}.

Uses a strict allowlist of read-only git subcommands (`diff`, `log`, `show`,
`blame`) and safe non-file-I/O flags so unknown options (such as `--output`,
`--contents`, `--ignore-revs-file`, `-O`, `--no-index`, `-c`, `-C`, `--exec`)
are denied by default. Shared with `claude_gate.py`.
"""

from __future__ import annotations

import json
import os
import re
import shlex
import sys

ALLOWED_READ_TOOLS = frozenset({
    "read_file",
    "finish",
    "view_file",
    "list_dir",
    "grep_search",
    "find_by_name",
})
ALLOWED_GIT_SUBCOMMANDS = frozenset({"diff", "log", "show", "blame"})
SHELL_META = re.compile(r"[;&|><`$(){}\n\r]")

# Strict allowlist of read-only git flags that never read or write arbitrary host paths.
ALLOWED_GIT_BOOL_FLAGS = frozenset({
    "--stat",
    "--numstat",
    "--shortstat",
    "--name-only",
    "--name-status",
    "--oneline",
    "--no-patch",
    "-s",
    "--patch",
    "-p",
    "--no-color",
    "--no-ext-diff",
    "--no-textconv",
    "--ignore-space-change",
    "-b",
    "--ignore-all-space",
    "-w",
    "--ignore-blank-lines",
    "--word-diff",
    "--compact-summary",
    "--summary",
    "--no-merges",
    "--merges",
    "--first-parent",
    "--reverse",
    "--graph",
    "--decorate",
    "--no-decorate",
    "--all",
    "--cached",
    "--staged",
    "--porcelain",
    "--line-porcelain",
    "--show-email",
    "-e",
    "-M",
    "--find-renames",
    "--find-copies",
    "--follow",
    "--full-history",
    "--raw",
    "--abbrev-commit",
    "--no-abbrev-commit",
    "--ignore-submodules",
    "--check",
})

BLAME_BOOL_FLAGS = frozenset({
    "-w",
    "-M",
    "-e",
    "-s",
    "-b",
    "--ignore-space-change",
    "--ignore-all-space",
    "--porcelain",
    "--line-porcelain",
    "--show-email",
})
BLAME_VALUE_FLAGS = frozenset({"-L", "--date", "--abbrev"})

# Value-taking git flags allowed only when their argument cannot be a host file path.
NUMERIC_GIT_FLAGS = frozenset({"-n", "--max-count", "-U", "--unified", "--skip", "--abbrev"})
STAT_WIDTH_RE = re.compile(r"^\d+(?:,\d+){0,2}$")
LINE_RANGE_FLAGS = frozenset({"-L"})
STRING_GIT_FLAGS = frozenset({
    "--format",
    "--pretty",
    "--grep",
    "--author",
    "--committer",
    "--since",
    "--after",
    "--until",
    "--before",
    "--diff-filter",
    "--word-diff",
    "--color",
    "--date",
    "-S",
    "-G",
})
ALLOWED_GIT_VALUE_FLAGS = NUMERIC_GIT_FLAGS | LINE_RANGE_FLAGS | STRING_GIT_FLAGS
DIGITS_RE = re.compile(r"^\d+$")
LINE_RANGE_RE = re.compile(r"^\d+(?:,(?:\+|-)?\d+)?$")


def within_root(path_str: str, root: str) -> bool:
    if not path_str:
        return False
    candidate = path_str if os.path.isabs(path_str) else os.path.join(root, path_str)
    real_root = os.path.realpath(root)
    real_path = os.path.realpath(candidate)
    return real_path == real_root or real_path.startswith(real_root + os.sep)


def has_parent_traversal(path_str: str) -> bool:
    if os.path.isabs(path_str):
        return True
    parts = path_str.replace("\\", "/").split("/")
    return ".." in parts


def _validate_flag_value(flag: str, val: str) -> str | None:
    if flag == "--stat":
        if not STAT_WIDTH_RE.fullmatch(val):
            return f"Git option --stat expects numeric width(s) like 200 (got {val!r})."
        return None
    if flag in NUMERIC_GIT_FLAGS:
        if not DIGITS_RE.fullmatch(val):
            return f"Git option {flag} expects a non-negative integer (got {val!r})."
        return None
    if flag in LINE_RANGE_FLAGS:
        if not LINE_RANGE_RE.fullmatch(val):
            return f"Git option -L only allows numeric line ranges like 10,20 (got {val!r})."
        return None
    if flag == "--color" and val not in ("never", "always", "auto"):
        return f"Unsupported --color value {val!r}."
    if flag == "--word-diff" and val not in ("plain", "porcelain", "color", "none"):
        return f"Unsupported --word-diff value {val!r}."
    return None


def _validate_positional_arg(tok: str, root: str | None) -> str | None:
    if has_parent_traversal(tok):
        return f"Path outside repository checkout is not allowed: {tok!r}."
    if ":" in tok:
        _, path_part = tok.split(":", 1)
        if path_part and has_parent_traversal(path_part):
            return f"Revision path outside repository checkout is not allowed: {tok!r}."
    if root:
        candidate = os.path.join(root, tok)
        if os.path.lexists(candidate) and not within_root(tok, root):
            return f"Symlink target outside repository checkout is not allowed: {tok!r}."
    return None


def validate_readonly_git(tokens: list[str], root: str | None = None) -> str | None:
    """Return None if `tokens` is an allowlisted read-only git command, else a denial reason."""
    if len(tokens) < 2 or tokens[0] != "git" or tokens[1] not in ALLOWED_GIT_SUBCOMMANDS:
        return "Only single sandboxed read-only git (diff, log, show, blame) commands are allowed in review."

    subcmd = tokens[1]
    bool_flags = BLAME_BOOL_FLAGS if subcmd == "blame" else ALLOWED_GIT_BOOL_FLAGS
    value_flags = BLAME_VALUE_FLAGS if subcmd == "blame" else ALLOWED_GIT_VALUE_FLAGS
    after_dashdash = False
    i = 2
    while i < len(tokens):
        tok = tokens[i]
        if after_dashdash:
            err = _validate_positional_arg(tok, root)
            if err:
                return err
            i += 1
            continue

        if tok == "--":
            after_dashdash = True
            i += 1
            continue

        if tok.startswith("-"):
            # Shorthand count `-10` for git log/show.
            if subcmd in ("log", "show") and DIGITS_RE.fullmatch(tok[1:]):
                i += 1
                continue

            # Attached short value flags like `-n10`, `-U3`, `-L1,20`.
            if len(tok) > 2 and tok[:2] in ("-n", "-U", "-L") and tok[:2] in value_flags:
                err = _validate_flag_value(tok[:2], tok[2:])
                if err:
                    return err
                i += 1
                continue

            if "=" in tok:
                flag, val = tok.split("=", 1)
                if flag == "--stat" and subcmd != "blame":
                    err = _validate_flag_value(flag, val)
                    if err:
                        return err
                    i += 1
                    continue
                if flag not in value_flags:
                    return f"Git option {flag!r} is not allowed for git {subcmd} in read-only review."
                err = _validate_flag_value(flag, val)
                if err:
                    return err
                i += 1
                continue

            if tok in bool_flags:
                i += 1
                continue

            if tok in value_flags:
                if i + 1 >= len(tokens):
                    return f"Git option {tok!r} requires a value."
                err = _validate_flag_value(tok, tokens[i + 1])
                if err:
                    return err
                i += 2
                continue

            return f"Git option {tok!r} is not allowed for git {subcmd} in read-only review."

        err = _validate_positional_arg(tok, root)
        if err:
            return err
        i += 1

    return None


def evaluate(payload: dict, *, root: str | None = None) -> dict:
    call = payload.get("toolCall") or {}
    name = call.get("name") or ""
    args = call.get("args") or {}

    if name in ALLOWED_READ_TOOLS:
        return {"decision": "allow"}

    if name == "run_command":
        cmd = (args.get("CommandLine") or "").strip()
        if args.get("BypassSandbox") or not cmd or SHELL_META.search(cmd):
            return {
                "decision": "deny",
                "reason": "Only single sandboxed read-only git (diff, log, show, blame) commands are allowed in review.",
            }
        try:
            tokens = shlex.split(cmd)
        except ValueError:
            tokens = []
        err = validate_readonly_git(tokens, root=root or os.getcwd())
        if err is None:
            return {"decision": "allow"}
        return {"decision": "deny", "reason": err}

    return {"decision": "deny", "reason": f"Tool {name} is not allowed in review."}


def main() -> int:
    try:
        data = json.load(sys.stdin)
    except ValueError:
        print(json.dumps({"decision": "deny", "reason": "Malformed hook payload."}))
        return 0
    print(json.dumps(evaluate(data)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
