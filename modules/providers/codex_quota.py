#!/usr/bin/env python3
"""Read Codex account quota without starting a model turn."""

from __future__ import annotations

import datetime
import json
import subprocess
import sys


def query():
    def request(number, method, params):
        print(json.dumps({"id": number, "method": method, "params": params}), flush=True)

    request(1, "initialize", {"clientInfo": {"name": "gaffer", "version": "1"}})
    for line in sys.stdin:
        message = json.loads(line)
        if message.get("id") == 1:
            print('{"method":"initialized"}', flush=True)
            request(2, "account/rateLimits/read", {})
        if message.get("id") == 2:
            return message.get("result", {}).get("rateLimits") or {}


def windows():
    try:
        result = subprocess.run(
            [sys.executable, __file__, "read"],
            capture_output=True,
            text=True,
            timeout=8,
            check=True,
        )
        data = json.loads(result.stdout)
        values = []
        for key in ("primary", "secondary"):
            window = data.get(key)
            if window and window.get("windowDurationMins") in (300, 10080):
                reset = datetime.datetime.fromtimestamp(window["resetsAt"], datetime.timezone.utc)
                values.append({
                    "kind": "five_hour" if window["windowDurationMins"] == 300 else "seven_day",
                    "percentUsed": window["usedPercent"],
                    "resetsAt": reset.isoformat(),
                })
        return values
    except (OSError, subprocess.SubprocessError, ValueError, TypeError, KeyError):
        return []


if __name__ == "__main__":
    if len(sys.argv) > 1 and sys.argv[1] == "read":
        with subprocess.Popen(
            ["codex", "app-server"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            text=True,
            stderr=subprocess.DEVNULL,
        ) as server:
            output = sys.stdout
            sys.stdin, sys.stdout = server.stdout, server.stdin
            try:
                print(json.dumps(query()), file=output)
            finally:
                server.terminate()
    else:
        resets = [
            datetime.datetime.fromisoformat(w["resetsAt"]).timestamp()
            for w in windows()
            if w["percentUsed"] >= 100
        ]
        if resets:
            print(int(max(resets)))
