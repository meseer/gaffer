#!/usr/bin/env python3
"""Antigravity SessionStart / PreInvocation hook for zero-token CI runner status.

Reads hook JSON on stdin and emits strict camelCase hook JSON on stdout.
Uses `metadata.user_markdown` with `systemMessage: ""` so the user sees the
status inline while ZERO tokens are sent to the model.
"""

from __future__ import annotations

import json
import math
import os
import shutil
import subprocess
import sys


def _state_file(payload: dict) -> str:
    art_dir = payload.get("artifactDirectoryPath") or ""
    if not art_dir:
        return ""
    return os.path.join(art_dir, "scratch", ".gaffer_runner_state.json")


def _load_state(path: str) -> dict:
    if not path or not os.path.isfile(path):
        return {}
    try:
        with open(path) as f:
            data = json.load(f)
        return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def _save_state(path: str, data: dict) -> None:
    if not path:
        return
    try:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w") as f:
            json.dump(data, f)
    except OSError:
        pass


def _pick_primary(snap: dict) -> dict | None:
    runners = snap.get("runners") or []
    if not runners:
        return None
    cur = (snap.get("current_repo") or "").lower()
    if cur:
        for r in runners:
            if (r.get("repo") or "").lower() == cur:
                return r
    for r in runners:
        if r.get("status") != "online":
            return r
    for r in runners:
        if r.get("busy"):
            return r
    return runners[0]


def format_markdown(snap: dict) -> str:
    free_gb = float(snap.get("free_gb") or 0.0)
    low_disk = float(snap.get("low_disk_gb") or 5.0)
    free_str = f"{free_gb:.1f}G free" if free_gb < low_disk else f"{math.floor(free_gb)}G free"
    problems = snap.get("problems") or []
    primary = _pick_primary(snap)
    if not primary:
        prefix = "**⚠ CI runner:** " if problems else "**CI runner:** "
        return f"{prefix}none registered · {free_str}"

    state = primary.get("status") or "unknown"
    if state == "online":
        state = "busy" if primary.get("busy") else "idle"
    elif state == "error":
        return f"**⚠ CI runner:** status unavailable ({primary.get('error') or 'poll failed'})"

    parts = [f"{primary.get('name')} `{state}`"]
    job = primary.get("job")
    if isinstance(job, dict):
        pr = job.get("pr")
        url = job.get("url") or ""
        if pr is not None and url:
            ref = f"[PR #{pr}]({url})"
        elif pr is not None:
            ref = f"PR #{pr}"
        else:
            ref = job.get("branch") or ""
        parts.append(f"{job.get('workflow', '')} {job.get('name', '')} ({ref})".strip())

    others = [
        r for r in (snap.get("runners") or [])
        if not (r.get("repo") == primary.get("repo") and r.get("name") == primary.get("name"))
    ]
    other_offline = [r.get("name") for r in others if r.get("status") != "online"]
    other_busy = [r.get("name") for r in others if r.get("status") == "online" and r.get("busy")]
    if other_offline:
        parts.append(f"{len(other_offline)} other offline ({', '.join(other_offline)})")
    elif other_busy:
        parts.append(f"+{len(other_busy)} busy ({', '.join(other_busy)})")
    elif others:
        parts.append(f"+{len(others)} idle")

    parts.append(f"{primary.get('queued', 0)} queued")
    parts.append(free_str)

    prefix = "**⚠ CI runner:** " if problems else "**CI runner:** "
    return prefix + " · ".join(parts)


def _problem_key(snap: dict) -> str:
    """Stable problem identity ignoring dynamic display text (e.g. changing free GB)."""
    problems = snap.get("problems") or []
    if not problems:
        return ""
    keys = sorted({
        f"{p.get('kind', '')}:{p.get('repo', '')}:{p.get('runner', '')}"
        for p in problems
    })
    return "|".join(keys)


def _user_only_step(markdown: str) -> dict:
    # systemMessage == "" sends ZERO tokens to the model while rendering user_markdown inline.
    return {
        "injectSteps": [
            {
                "systemMessage": {
                    "systemMessage": "",
                    "metadata": {
                        "user_markdown": markdown,
                    },
                }
            }
        ]
    }


def _status_command_params(event: str, cwd: str) -> tuple[list[str], float]:
    """Choose cache TTL and subprocess timeout aligned inside hooks.json limits."""
    gaffer_bin = os.environ.get("GAFFER_BIN") or shutil.which("gaffer") or ""
    if not gaffer_bin:
        return [], 0.0
    if event == "PreInvocation":
        # Accept a slightly older cached reading (5m) and cap runtime at 3s
        # (well under hooks.json's 5s limit) so user turns aren't held up.
        ttl, timeout = "5m", 3.0
    else:
        # SessionStart runs once per session; cap at 7s (under hooks.json's 10s limit).
        ttl, timeout = "30s", 7.0
    cmd = [gaffer_bin, "runner", "status", "--json", "--cache-ttl", ttl]
    if cwd:
        cmd.extend(["--dir", cwd])
    return cmd, timeout


def _fetch_status(event: str, cwd: str) -> dict | None:
    cmd, timeout = _status_command_params(event, cwd)
    if not cmd:
        return None
    try:
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout, check=False)
        if res.returncode != 0 or not res.stdout.strip():
            return None
        data = json.loads(res.stdout)
        return data if isinstance(data, dict) else None
    except (OSError, subprocess.SubprocessError, ValueError):
        return None


def handle(payload: dict, snap: dict | None = None) -> dict:
    event = payload.get("hookEventName") or ""
    conv_id = payload.get("conversationId") or "default"
    cwd = payload.get("cwd") or ""

    if event == "PreInvocation":
        # Only check once per user turn (invocationNum == 0), never on tool-call loops.
        if int(payload.get("invocationNum") or 0) != 0:
            return {}

    if snap is None:
        snap = _fetch_status(event, cwd)
    if snap is None:
        return {}

    state_path = _state_file(payload)
    state = _load_state(state_path)
    pkey = _problem_key(snap)

    if event == "SessionStart":
        if pkey:
            state[conv_id] = pkey
        else:
            state.pop(conv_id, None)
        _save_state(state_path, state)
        return _user_only_step(format_markdown(snap))

    if event == "PreInvocation":
        if not pkey:
            if conv_id in state:
                state.pop(conv_id, None)
                _save_state(state_path, state)
            return {}
        if state.get(conv_id) == pkey:
            return {}
        state[conv_id] = pkey
        _save_state(state_path, state)
        return _user_only_step(format_markdown(snap))

    return {}


def main() -> int:
    try:
        payload = json.load(sys.stdin)
    except ValueError:
        print("{}")
        return 0
    if not isinstance(payload, dict):
        print("{}")
        return 0
    print(json.dumps(handle(payload)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
