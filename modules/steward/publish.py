#!/usr/bin/env python3
"""Publish the steward's validated result to GitHub Issues (default) or Linear.

The model never writes anywhere; this validates kebab-case keys, caps new issues at
MAX_NEW per week, protects in-progress (`BUILDING`) issues from cancellation, holds
`next_refactor` until REPORT_ONLY reports exist, and blocks `usage` issues from ever
becoming `next_refactor`.

    python3 modules/steward/publish.py result.json .steward-context [--config cfg.json] [--usage '...'] [--dry-run]
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import config as steward_config  # noqa: E402
from trackers import base as tracker_base, build_tracker  # noqa: E402

MAX_NEW = 5
REPORT_ONLY = 2
KEY = re.compile(r"^[a-z0-9]+(-[a-z0-9]+)*$")


class DryRun:
    """Prints each write instead of making it."""

    def __init__(self):
        self.made = 0
        self.actions: list[tuple] = []

    def prepare(self) -> None:
        pass

    def create(self, title: str, body: str, usage: bool = False) -> tuple[str, str]:
        self.made += 1
        self.actions.append(("create", title, usage))
        print(f"create {'usage' if usage else 'debt'} {title!r}")
        return f"DRY-{self.made}", f"https://example.test/issues/DRY-{self.made}"

    def comment(self, issue: str, body: str) -> None:
        self.actions.append(("comment", issue, body))
        print(f"comment {issue}: {body[:70]!r}")

    def update(self, issue: str, **change) -> None:
        self.actions.append(("update", issue, change))
        print(f"update {issue} " + " ".join(f"{k}={v}" for k, v in sorted(change.items()) if v is not None))

    def report(self, body: str) -> str:
        self.actions.append(("report", body))
        print("report:\n" + body)
        return "https://example.test/steward/report"


def publish(result: dict, debt: list, previous: dict, metrics: dict, usage: str, today: str, out) -> str:
    """Apply validated debt writes and publish the weekly report via `out`."""
    if hasattr(out, "prepare"):
        out.prepare()
    reports_so_far = previous.get("reports_so_far", 0)
    existing = {d["key"]: d for d in debt if d.get("key")}
    issue_of = {key: d["identifier"] for key, d in existing.items()}
    url_of = {key: d["url"] for key, d in existing.items()}
    usage_keys = {key for key, d in existing.items() if d.get("kind") == "usage"}
    closed: set[str] = set()
    notes: list[str] = []

    opened = 0
    for item in result["debt"]:
        key, action = item["key"], item["action"]
        if not KEY.match(key):
            notes.append(f"Skipped `{key}`: not a kebab-case key.")
            continue
        if action == "open" and key in existing:
            action = "update"
        if action in ("update", "close") and key not in existing:
            notes.append(f"Skipped {action} of `{key}`: no open debt issue has that key.")
            continue

        if action == "open":
            if opened >= MAX_NEW:
                notes.append(f"Not opened this week (limit {MAX_NEW}): {item['title']}")
                continue
            footer = (
                f"\n\n*Kind: {item['kind']} · Standards: {', '.join(item['standards']) or 'none'}"
                f" · Found by the steward on {today} · Key: `{key}`*\n"
            )
            issue_of[key], url_of[key] = out.create(
                item["title"],
                item["body"] + footer,
                usage=item["kind"] == "usage",
            )
            if item["kind"] == "usage":
                usage_keys.add(key)
            out.comment(issue_of[key], tracker_base.key_comment(key))
            opened += 1
        elif action == "update":
            out.comment(issue_of[key], f"{tracker_base.PREFIX} {item['body']}")
        elif existing[key]["state"]["type"] in tracker_base.BUILDING:
            out.comment(
                issue_of[key],
                f"{tracker_base.PREFIX} This no longer looks worth doing, but it is "
                f"{existing[key]['state']['name']}, so it is left to finish: {item['body']}",
            )
            notes.append(f"Not canceled: {issue_of[key]} is {existing[key]['state']['name']}.")
        else:
            out.comment(issue_of[key], f"{tracker_base.PREFIX} Closing: {item['body']}")
            out.update(issue_of[key], state=tracker_base.CANCELED)
            closed.add(key)

    nxt = result.get("next_refactor") or ""
    if nxt and reports_so_far < REPORT_ONLY:
        notes.append(f"Next refactor not set: the steward reports only until {REPORT_ONLY} reports exist.")
        nxt = ""
    if nxt and (nxt not in issue_of or nxt in closed):
        notes.append(f"Next refactor `{nxt}` has no open issue; none chosen.")
        nxt = ""
    if nxt in usage_keys:
        notes.append(f"Next refactor `{nxt}` is a usage issue, not a refactor; none chosen.")
        nxt = ""

    for key, d in existing.items():
        labelled = tracker_base.NEXT in {label["name"] for label in d["labels"]["nodes"]}
        if labelled and key != nxt and key not in closed:
            out.update(
                d["identifier"],
                remove=tracker_base.NEXT,
                priority=tracker_base.MEDIUM if d["priority"] == tracker_base.HIGH else None,
            )
    if nxt:
        picked = existing.get(nxt, {"labels": {"nodes": []}, "priority": tracker_base.MEDIUM})
        change: dict = {}
        if tracker_base.NEXT not in {label["name"] for label in picked["labels"]["nodes"]}:
            change["add"] = tracker_base.NEXT
        if picked["priority"] == 0 or picked["priority"] > tracker_base.HIGH:
            change["priority"] = tracker_base.HIGH
        if change:
            out.update(issue_of[nxt], **change)

    def link(key: str) -> str:
        return f"[{issue_of[key]}]({url_of[key]})" if key in issue_of else f"`{key}`"

    report = re.sub(r"\{\{debt:([\w-]+)\}\}", lambda m: link(m.group(1)), result["report"])
    footer = [f"**Next refactor:** {link(nxt)}" if nxt else "**Next refactor:** none this week."]
    footer += [f"> {n}" for n in notes]
    footer.append(f"*Report {reports_so_far + 1} · {usage or 'usage unavailable'}*")
    data = {
        "report": reports_so_far + 1,
        "metrics": metrics,
        "debt": {key: issue for key, issue in sorted(issue_of.items()) if key not in closed},
    }
    body = (
        f"**Codebase health, {today}:** {result['summary']}\n\n{report.strip()}\n\n---\n\n"
        + "\n\n".join(footer)
        + "\n\n"
        + tracker_base.data_block(data)
    )

    url = out.report(body)
    return f"Published {url}: {opened} debt issues opened, next refactor: {issue_of[nxt] if nxt else 'none'}."


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("result_json")
    parser.add_argument("context_dir")
    parser.add_argument("--config", default="")
    parser.add_argument("--usage", default="")
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args(argv)

    result = json.loads(Path(args.result_json).read_text())
    context = Path(args.context_dir)
    read = lambda name: json.loads((context / name).read_text())  # noqa: E731

    if args.dry_run:
        sink = DryRun()
    else:
        cfg = (
            json.loads(Path(args.config).read_text())
            if args.config and os.path.isfile(args.config)
            else steward_config.load_steward_config()
        )
        sink = build_tracker(cfg)

    line = publish(
        result,
        read("debt.json"),
        read("previous.json"),
        read("metrics.json"),
        args.usage,
        datetime.date.today().isoformat(),
        sink,
    )
    print(line)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as f:
            f.write(line + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
