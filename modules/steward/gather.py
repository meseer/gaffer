#!/usr/bin/env python3
"""Collect weekly steward context so the model job needs zero GitHub/Linear access.

Writes into `<out-dir>`:
  metrics.json   codebase measurements (generic, or caller `.github/steward/metrics.py`)
  previous.json  last week's report text, metrics, and debt key map
  prs.json       PRs merged since last report, with latest review findings
  debt.json      open debt & usage issues with their steward keys
  area.json      this week's deep-read area and rotation
  usage.json     optional Cloudflare usage analytics (or `{"unavailable": "..."}`)

    python3 modules/steward/gather.py <out-dir> [--repo-root .] [--config cfg.json] [--area name]
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import subprocess
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import cloudflare_usage  # noqa: E402
import config as steward_config  # noqa: E402
import metrics as metrics_mod  # noqa: E402
from sources import github as gh_source  # noqa: E402
from trackers import base as tracker_base, build_tracker  # noqa: E402


def previous_report(found: list[dict]) -> dict:
    """Return summary of the newest steward report (from newest-first list)."""
    if not found:
        return {"reports_so_far": 0}
    update, data = found[0], tracker_base.read_data(found[0]["body"]) or {}
    return {
        "reports_so_far": data.get("report", len(found)),
        "url": update["url"],
        "created": update["createdAt"],
        "metrics": data.get("metrics"),
        "debt_keys": data.get("debt", {}),
        "report": tracker_base.without_data(update["body"]),
    }


def open_debt(issues: list[dict], keys: dict[str, str]) -> list[dict]:
    """Attach each open debt/usage issue to its stable steward key (if any)."""
    key_of = {issue: key for key, issue in keys.items()}
    return [
        {
            "key": key_of.get(i["identifier"]) or tracker_base.filed_key(i["comments"]["nodes"]),
            "identifier": i["identifier"],
            "url": i["url"],
            "kind": "debt"
            if tracker_base.DEBT in {label["name"] for label in i["labels"]["nodes"]}
            else "usage",
            "title": i["title"],
            "body": i["description"],
            "state": i["state"],
            "priority": i["priority"],
            "labels": i["labels"],
            "createdAt": i["createdAt"],
            "updatedAt": i["updatedAt"],
        }
        for i in sorted(issues, key=lambda i: i["createdAt"])
    ]


def collect_metrics(repo_root: Path) -> dict:
    """Run optional caller `.github/steward/metrics.py` if present, else generic git metrics."""
    custom = repo_root / ".github" / "steward" / "metrics.py"
    if custom.is_file():
        res = subprocess.run(
            [sys.executable, str(custom)],
            cwd=repo_root,
            check=True,
            capture_output=True,
            text=True,
        )
        return json.loads(res.stdout)
    return metrics_mod.measure_repo(repo_root)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("out_dir")
    parser.add_argument("--repo-root", default=".")
    parser.add_argument("--config", default="")
    parser.add_argument("--area", default="")
    args = parser.parse_args()

    out = Path(args.out_dir)
    out.mkdir(parents=True, exist_ok=True)
    repo_root = Path(args.repo_root).resolve()

    cfg = (
        json.loads(Path(args.config).read_text())
        if args.config and os.path.isfile(args.config)
        else steward_config.load_steward_config(str(repo_root / ".github" / "gaffer.yml"))
    )
    tracker = build_tracker(cfg)
    repo = os.environ.get("GH_REPO") or os.environ["GITHUB_REPOSITORY"]

    previous = previous_report(tracker.reports())
    since = previous.get("created") or (
        datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(days=7)
    ).isoformat()

    areas = cfg.get("areas") or metrics_mod.auto_areas(repo_root)
    week = datetime.date.today().isocalendar()[1]
    chosen = args.area.strip()
    area = next((a for a in areas if a["name"] == chosen), areas[week % len(areas)])

    files = {
        "metrics.json": collect_metrics(repo_root),
        "previous.json": previous,
        "prs.json": gh_source.merged_prs(repo, since, review_marker=cfg.get("review_marker") or "gaffer-review-data", cwd=repo_root),
        "debt.json": open_debt(tracker.open_debt(), previous.get("debt_keys", {})),
        "area.json": {**area, "week": week, "rotation": [a["name"] for a in areas]},
        "usage.json": cloudflare_usage.collect(
            account_id=cfg.get("cloudflare_account") or "",
            api_script=cfg.get("cloudflare_api_script") or "",
        ),
    }
    for name, data in files.items():
        (out / name).write_text(json.dumps(data, indent=2) + "\n")
    print(
        f"Gathered: {len(files['prs.json'])} merged PRs since {since[:10]}, "
        f"{len(files['debt.json'])} open debt issues, area: {area['name']}, "
        f"usage: {files['usage.json'].get('unavailable') or 'gathered'}."
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
