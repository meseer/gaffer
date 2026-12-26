#!/usr/bin/env python3
"""Zero-config GitHub Issues tracker for the weekly steward (uses only GITHUB_TOKEN)."""

from __future__ import annotations

import json
import os
import subprocess
import tempfile

from . import base

REPORT_LABEL = "steward-report"
DEBT_LABEL = "debt"
NEXT_LABEL = "next-refactor"
USAGE_LABEL = "usage-regression"
REPORT_ISSUE_TITLE = "[Steward] Weekly codebase health reports"
TRUSTED_COMMENT_AUTHOR = "github-actions[bot]"


def _gh(args: list[str]) -> str:
    return subprocess.run(["gh", *args], check=True, capture_output=True, text=True).stdout


def trusted_comment_authors(env=os.environ) -> frozenset[str]:
    """Trusted bot logins for steward reports and debt keys (always includes github-actions[bot] plus GAFFER_BOT_LOGIN)."""
    authors = {TRUSTED_COMMENT_AUTHOR}
    for entry in (env.get("GAFFER_BOT_LOGIN") or "").split(","):
        if entry.strip():
            authors.add(entry.strip())
    return frozenset(authors)


def _is_trusted_comment(comment: dict) -> bool:
    """Only trust comments posted by GitHub Actions or the configured gaffer GitHub App bot."""
    return (comment.get("user") or {}).get("login") in trusted_comment_authors()


class GitHubTracker:
    """Stores weekly reports as comments on one tracking issue, and debt items as labelled issues."""

    def __init__(self, repo: str | None = None):
        self.repo = (repo or os.environ.get("GH_REPO") or os.environ.get("GITHUB_REPOSITORY") or "").strip()
        if not self.repo:
            raise RuntimeError("GH_REPO or GITHUB_REPOSITORY must be set for the GitHub steward tracker.")
        self._labels_ensured = False

    def prepare(self) -> None:
        self._ensure_labels()

    def _ensure_labels(self) -> None:
        if self._labels_ensured:
            return
        specs = (
            (REPORT_LABEL, "0e8a16", "Weekly steward health report thread"),
            (DEBT_LABEL, "fbca04", "Technical debt tracked by gaffer steward"),
            (NEXT_LABEL, "d93f0b", "Next refactor selected by gaffer steward"),
            (USAGE_LABEL, "b60205", "Platform usage regression detected by gaffer steward"),
        )
        existing: set[str] = set()
        try:
            raw = _gh(["api", f"repos/{self.repo}/labels?per_page=100", "--paginate", "--jq", ".[].name"])
            existing = {line.strip().lower() for line in raw.splitlines() if line.strip()}
        except subprocess.CalledProcessError:
            pass
        for name, color, desc in specs:
            if name.lower() in existing:
                continue
            try:
                _gh([
                    "api", "-X", "POST", f"repos/{self.repo}/labels",
                    "-f", f"name={name}",
                    "-f", f"color={color}",
                    "-f", f"description={desc}",
                ])
            except subprocess.CalledProcessError:
                # Already exists (e.g. listing failed or race) — never overwrite existing repo label metadata.
                pass
        self._labels_ensured = True

    def _report_issue(self, create: bool = False) -> tuple[int, str] | None:
        raw = _gh([
            "api", f"repos/{self.repo}/issues?labels={REPORT_LABEL}&state=all&sort=created&direction=asc&per_page=10",
        ])
        issues = [i for i in json.loads(raw) if "pull_request" not in i]
        if issues:
            return int(issues[0]["number"]), str(issues[0].get("state") or "open")
        if not create:
            return None
        self._ensure_labels()
        created = json.loads(_gh([
            "api", "-X", "POST", f"repos/{self.repo}/issues",
            "-f", f"title={REPORT_ISSUE_TITLE}",
            "-f", "body=Weekly codebase health reports posted by `gaffer` steward.",
            "-f", f"labels[]={REPORT_LABEL}",
        ]))
        return int(created["number"]), "open"

    def _report_issue_number(self, create: bool = False) -> int | None:
        found = self._report_issue(create=create)
        return found[0] if found else None

    def reports(self) -> list[dict]:
        num = self._report_issue_number(create=False)
        if num is None:
            return []
        comments = json.loads(_gh(["api", f"repos/{self.repo}/issues/{num}/comments", "--paginate"]))
        found = []
        for c in comments:
            if not _is_trusted_comment(c):
                continue
            if base.read_data(c.get("body") or "") is not None:
                found.append({
                    "id": str(c["id"]),
                    "createdAt": c["created_at"],
                    "url": c["html_url"],
                    "body": c["body"],
                })
        return sorted(found, key=lambda u: u["createdAt"], reverse=True)

    def open_debt(self) -> list[dict]:
        issues_by_num: dict[int, dict] = {}
        for label in (DEBT_LABEL, USAGE_LABEL):
            raw = _gh(["api", f"repos/{self.repo}/issues?labels={label}&state=open&per_page=100", "--paginate"])
            for item in json.loads(raw):
                if "pull_request" in item:
                    continue
                issues_by_num[int(item["number"])] = item
        out: list[dict] = []
        for num in sorted(issues_by_num):
            i = issues_by_num[num]
            comments = json.loads(_gh(["api", f"repos/{self.repo}/issues/{num}/comments", "--paginate"]))
            trusted_comments = [c for c in comments if _is_trusted_comment(c)]
            label_names = [l["name"] for l in i.get("labels") or []]
            # Normalize to the same shape `gather.py` and `publish.py` expect.
            mapped_labels = []
            for name in label_names:
                if name == DEBT_LABEL:
                    mapped_labels.append({"name": base.DEBT})
                elif name == NEXT_LABEL:
                    mapped_labels.append({"name": base.NEXT})
                else:
                    mapped_labels.append({"name": name})
            assigned = bool(i.get("assignees") or i.get("assignee"))
            state = {"name": "Assigned", "type": "started"} if assigned else {"name": "Open", "type": "unstarted"}
            out.append({
                "id": str(num),
                "identifier": f"#{num}",
                "url": i["html_url"],
                "title": i["title"],
                "description": i.get("body") or "",
                "priority": base.HIGH if NEXT_LABEL in label_names else base.MEDIUM,
                "createdAt": i["created_at"],
                "updatedAt": i["updated_at"],
                "state": state,
                "labels": {"nodes": mapped_labels},
                "comments": {
                    "nodes": [{"body": c.get("body") or "", "createdAt": c["created_at"]} for c in trusted_comments]
                },
            })
        return out

    def _issue_num(self, issue: str) -> str:
        return issue.lstrip("#")

    def create(self, title: str, body: str, usage: bool = False) -> tuple[str, str]:
        self._ensure_labels()
        label = USAGE_LABEL if usage else DEBT_LABEL
        with tempfile.NamedTemporaryFile("w", delete=False) as tf:
            tf.write(body)
            path = tf.name
        try:
            made = json.loads(_gh([
                "api", "-X", "POST", f"repos/{self.repo}/issues",
                "-f", f"title={title}",
                "-F", f"body=@{path}",
                "-f", f"labels[]={label}",
            ]))
        finally:
            os.unlink(path)
        return f"#{made['number']}", made["html_url"]

    def comment(self, issue: str, body: str) -> None:
        num = self._issue_num(issue)
        with tempfile.NamedTemporaryFile("w", delete=False) as tf:
            tf.write(body)
            path = tf.name
        try:
            _gh(["api", "-X", "POST", f"repos/{self.repo}/issues/{num}/comments", "-F", f"body=@{path}"])
        finally:
            os.unlink(path)

    def update(
        self,
        issue: str,
        *,
        state: str | None = None,
        priority: int | None = None,
        add: str | None = None,
        remove: str | None = None,
    ) -> None:
        num = self._issue_num(issue)
        if state == base.CANCELED:
            _gh(["api", "-X", "PATCH", f"repos/{self.repo}/issues/{num}", "-f", "state=closed", "-f", "state_reason=not_planned"])
        if add == base.NEXT:
            self._ensure_labels()
            _gh(["api", "-X", "POST", f"repos/{self.repo}/issues/{num}/labels", "-f", f"labels[]={NEXT_LABEL}"])
        if remove == base.NEXT:
            subprocess.run(
                ["gh", "api", "-X", "DELETE", f"repos/{self.repo}/issues/{num}/labels/{NEXT_LABEL}"],
                capture_output=True,
                text=True,
                check=False,
            )

    def report(self, body: str) -> str:
        found = self._report_issue(create=True)
        assert found is not None
        num, state = found
        if state != "open":
            _gh(["api", "-X", "PATCH", f"repos/{self.repo}/issues/{num}", "-f", "state=open"])
        with tempfile.NamedTemporaryFile("w", delete=False) as tf:
            tf.write(body)
            path = tf.name
        try:
            made = json.loads(_gh(["api", "-X", "POST", f"repos/{self.repo}/issues/{num}/comments", "-F", f"body=@{path}"]))
        finally:
            os.unlink(path)
        return made["html_url"]
