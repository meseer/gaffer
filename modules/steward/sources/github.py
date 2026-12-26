#!/usr/bin/env python3
"""GitHub forge source for the weekly steward (kept separate for future GitLab support)."""

from __future__ import annotations

import base64
import json
import os
import re
import subprocess
from datetime import datetime
from pathlib import Path

STOPPED = {"failure", "cancelled", "timed_out"}


def trusted_review_authors(owner: str, env=os.environ) -> set[str]:
    authors = {"github-actions[bot]", owner}
    for entry in (env.get("GAFFER_BOT_LOGIN") or "").split(","):
        if entry.strip():
            authors.add(entry.strip())
    return authors


def _gh(args: list[str], cwd: Path | None = None) -> str:
    return subprocess.run(
        ["gh", *args],
        cwd=cwd,
        check=True,
        capture_output=True,
        text=True,
    ).stdout


def _hidden_payload(body: str, marker: str) -> dict | None:
    match = re.search(rf"<!-- {re.escape(marker)}: ([A-Za-z0-9+/=]+) -->", body or "")
    if not match:
        return None
    try:
        return json.loads(base64.b64decode(match.group(1)))
    except ValueError:
        return None


def _load_json_array(raw: str) -> list[dict]:
    """Parse JSON array output from `gh api --paginate` (handles concatenated multi-page arrays)."""
    decoder = json.JSONDecoder()
    items: list[dict] = []
    idx = 0
    length = len(raw)
    while idx < length:
        while idx < length and raw[idx].isspace():
            idx += 1
        if idx >= length:
            break
        chunk, idx = decoder.raw_decode(raw, idx)
        if isinstance(chunk, list):
            items.extend(chunk)
    return items


def merged_prs(repo: str, since: str, review_marker: str = "gaffer-review-data", cwd: Path | None = None) -> list[dict]:
    """Return PRs merged into `repo` after `since` (ISO-8601), with latest review findings."""
    raw = _gh(
        [
            "pr", "list", "--repo", repo, "--state", "merged", "--limit", "200",
            "--search", f"merged:>={since[:10]}",
            "--json", "number,title,mergedAt,mergeCommit,additions,deletions,files",
        ],
        cwd=cwd,
    )
    prs = json.loads(raw)
    owner = repo.split("/")[0]
    trusted = trusted_review_authors(owner)
    out: list[dict] = []
    for pr in sorted(prs, key=lambda p: p["mergedAt"]):
        if pr["mergedAt"] <= since:
            continue
        comments = _load_json_array(_gh(["api", f"repos/{repo}/issues/{pr['number']}/comments", "--paginate"], cwd=cwd))
        reviews = _load_json_array(_gh(["api", f"repos/{repo}/pulls/{pr['number']}/reviews", "--paginate"], cwd=cwd))
        entries: list[tuple[str, dict]] = []
        for c in comments:
            entries.append((c.get("created_at") or "", c))
        for r in reviews:
            submitted = r.get("submitted_at") or ""
            if submitted:
                entries.append((submitted, r))
        entries.sort(key=lambda pair: pair[0])
        rounds = [
            data
            for _, item in entries
            if (item.get("user") or {}).get("login") in trusted
            for data in [_hidden_payload(item.get("body") or "", review_marker)]
            if data is not None
        ]
        out.append({
            "number": pr["number"],
            "title": pr["title"],
            "merged": pr["mergedAt"],
            "commit": (pr.get("mergeCommit") or {}).get("oid"),
            "additions": pr["additions"],
            "deletions": pr["deletions"],
            "files": [f["path"] for f in pr.get("files") or []],
            "review_rounds": len(rounds),
            "review_tier": rounds[-1].get("tier") if rounds else None,
            "findings": rounds[-1].get("findings") if rounds else None,
        })
    return out


def is_due_job(name: str) -> bool:
    """True for the `Due` gate job, whether top-level or prefixed by a reusable workflow caller."""
    return name == "Due" or name.endswith(" / Due")


def recent_steward_attempts(repo: str, workflow: str, week_start: datetime) -> list[dict]:
    """Return failed/cancelled steward workflow runs since `week_start` with artifact names."""
    raw = _gh([
        "run", "list", "--repo", repo, "--workflow", workflow, "--limit", "60",
        "--json", "databaseId,createdAt,conclusion",
    ])
    runs = json.loads(raw)
    attempts: list[dict] = []
    for r in runs:
        if r.get("conclusion") not in STOPPED:
            continue
        created = datetime.fromisoformat(r["createdAt"].replace("Z", "+00:00"))
        if created < week_start:
            continue
        rid = r["databaseId"]
        artifacts = _gh(["api", f"repos/{repo}/actions/runs/{rid}/artifacts", "--jq", ".artifacts[].name"]).split()
        jobs_payload = json.loads(_gh(["api", f"repos/{repo}/actions/runs/{rid}/jobs"]))
        job_conclusions = {
            j.get("conclusion")
            for j in jobs_payload.get("jobs") or []
            if not is_due_job(j.get("name") or "")
        }
        attempts.append({
            "created_at": r["createdAt"],
            "artifacts": artifacts,
            "stopped": bool(job_conclusions & STOPPED),
        })
    return attempts
