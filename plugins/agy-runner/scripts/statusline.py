#!/usr/bin/env python3
"""Antigravity CLI (`agy`) zero-token statusLine script for self-hosted CI runners.

Reads optional `agy` statusLine JSON on stdin (extracting `workspace.current_dir`),
invokes `gaffer runner status --short --cache-ttl 30s`, and prints a single-line
status bar to stdout. Consumes ZERO LLM tokens and shares gaffer's per-UID cache.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys

RESET = "\x1b[0m"
TURQUOISE = "\x1b[38;2;64;224;208m"
YELLOW = "\x1b[33m"
RED = "\x1b[31m"
# Allow cold multi-runner / busy-job polls to finish and populate gaffer's shared
# cache (matching claude-runner's 25s budget); warm cache hits return in ~15ms.
STATUS_TIMEOUT_SECS = 20.0


def extract_dir(payload: dict) -> str:
    ws = payload.get("workspace")
    if isinstance(ws, dict):
        for key in ("current_dir", "project_dir"):
            val = ws.get(key)
            if isinstance(val, str) and val.strip():
                return val.strip()
    for key in ("cwd", "current_dir", "project_dir"):
        val = payload.get(key)
        if isinstance(val, str) and val.strip():
            return val.strip()
    return ""


def find_gaffer() -> str:
    env_bin = os.environ.get("GAFFER_BIN", "").strip()
    if env_bin:
        return env_bin
    found = shutil.which("gaffer")
    if found:
        return found
    for candidate in ("/opt/homebrew/bin/gaffer", "/usr/local/bin/gaffer"):
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    return ""


def colorize(line: str, no_color: bool = False) -> str:
    if not line or no_color:
        return line
    if line.startswith("⚠"):
        color = RED if "offline" in line else YELLOW
        return f"{color}{line}{RESET}"
    return f"{TURQUOISE}{line}{RESET}"


def render(payload: dict, *, no_color: bool | None = None) -> str:
    if no_color is None:
        no_color = bool(os.environ.get("NO_COLOR"))
    gaffer_bin = find_gaffer()
    if not gaffer_bin:
        return colorize("⚠ runner: gaffer not found", no_color=no_color)

    cmd = [gaffer_bin, "runner", "status", "--short", "--cache-ttl", "30s"]
    cwd = extract_dir(payload)
    if cwd:
        cmd.extend(["--dir", cwd])

    try:
        res = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=STATUS_TIMEOUT_SECS,
            check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return colorize("⚠ runner: status unavailable", no_color=no_color)

    line = (res.stdout or "").strip().splitlines()[0] if (res.stdout or "").strip() else ""
    if res.returncode != 0 or not line:
        return colorize("⚠ runner: status unavailable", no_color=no_color)
    return colorize(line, no_color=no_color)


def _read_stdin_payload() -> dict:
    try:
        if sys.stdin is None or sys.stdin.isatty():
            return {}
        raw = sys.stdin.read()
        if not raw.strip():
            return {}
        data = json.loads(raw)
        return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def main() -> int:
    line = render(_read_stdin_payload())
    if line:
        print(line)
    return 0


if __name__ == "__main__":
    sys.exit(main())
