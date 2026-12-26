#!/usr/bin/env python3
"""PreToolUse read-only gate for Antigravity (`agy`) review sessions.

Reads a hook payload JSON on stdin and prints {"decision": "allow"} or
{"decision": "deny", "reason": "..."}.

Allows only read-only file inspection tools and single sandboxed read-only git
commands (`diff`, `log`, `show`, `blame`) without shell metacharacters or
dangerous git flags (`-c`, `--output`, `--ext-diff`, `--exec`, `--textconv`).
"""

from __future__ import annotations

import json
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
FORBIDDEN_GIT_PREFIXES = ("--output", "--ext-diff", "--exec", "--textconv", "--config")


def evaluate(payload: dict) -> dict:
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
        if (
            len(tokens) >= 2
            and tokens[0] == "git"
            and tokens[1] in ALLOWED_GIT_SUBCOMMANDS
            and not any(
                t == "-c" or t.startswith("-c") and len(t) > 2 and t[1] == "c" or t.startswith(FORBIDDEN_GIT_PREFIXES)
                for t in tokens[2:]
            )
        ):
            return {"decision": "allow"}
        return {
            "decision": "deny",
            "reason": "Only single sandboxed read-only git (diff, log, show, blame) commands are allowed in review.",
        }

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
