#!/usr/bin/env python3
"""Deterministic Markdown renderer and GitHub inline diff-comment builder for gaffer reviews.

Ensures every review—whether produced by Antigravity (Gemini), Claude, or Codex—renders
with identical, clean Markdown formatting and attaches open findings inline to the exact
lines in GitHub's PR diff whenever those lines appear in `diff.patch`.

Usage (called by modules/review/post.sh):
    python3 modules/review/render.py \
      --result result.json --diff diff.patch \
      --repo owner/repo --head <sha> \
      --footer '<sub>...</sub>' --marker gaffer-review \
      --data-b64 <base64> --avatar off \
      --reviewer-provider claude --number 12 --round 1 \
      --out-review review-payload.json --out-fallback fallback-body.md
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import sys
from typing import Any
from urllib.parse import quote

AVATARS = (
    "film-owl",
    "film-bot",
    "film-cat",
    "film-lantern",
    "soccer-bulldog",
    "soccer-owl",
    "soccer-bot",
    "soccer-fox",
)

MODEL_AVATARS = {
    "claude": "soccer-owl",
    "antigravity": "soccer-bot",
    "codex": "soccer-fox",
}

AVATAR_BASE_URL = "https://raw.githubusercontent.com/meseer/gaffer/main/assets/avatars"

SEVERITY_ORDER = {"blocking": 0, "issue": 1, "question": 2, "suggestion": 3}

HUNK_RE = re.compile(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@")


def resolve_avatar(mode: str, reviewer_provider: str = "", seed: str = "") -> str | None:
    """Resolve `review.avatar` mode (`off`, `by-model`, `random`, or named avatar) to an avatar slug."""
    m = (mode or "off").strip().lower()
    if not m or m == "off":
        return None
    if m == "by-model":
        return MODEL_AVATARS.get((reviewer_provider or "").strip().lower(), "soccer-bulldog")
    if m == "random":
        digest = hashlib.sha256((seed or "gaffer").encode("utf-8")).hexdigest()
        return AVATARS[int(digest[:16], 16) % len(AVATARS)]
    if m in AVATARS:
        return m
    return None


def avatar_badge_html(avatar_name: str | None) -> str:
    if not avatar_name:
        return ""
    return (
        f'<img src="{AVATAR_BASE_URL}/{avatar_name}.jpg" '
        f'width="22" height="22" alt="gaffer ({avatar_name})" align="absmiddle"> '
    )


def normalize_path(path: str) -> str:
    p = (path or "").strip()
    if p.startswith("b/"):
        p = p[2:]
    while p.startswith("./"):
        p = p[2:]
    return p


def parse_diff_right_hunks(diff_text: str) -> dict[str, list[set[int]]]:
    """Parse a unified git diff and return right-side line-number sets grouped by hunk per file."""
    hunks: dict[str, list[set[int]]] = {}
    current_file: str | None = None
    current_hunk: set[int] | None = None
    right_line = 0

    for raw in (diff_text or "").splitlines():
        if raw.startswith("diff --git "):
            current_file = None
            current_hunk = None
            continue
        if raw.startswith("+++ "):
            target = raw[4:].strip()
            if target == "/dev/null":
                current_file = None
            else:
                if target.startswith('"') and target.endswith('"'):
                    target = target[1:-1]
                current_file = normalize_path(target)
                hunks.setdefault(current_file, [])
            current_hunk = None
            continue
        if current_file is None:
            continue
        m = HUNK_RE.match(raw)
        if m:
            right_line = int(m.group(1))
            current_hunk = set()
            hunks[current_file].append(current_hunk)
            continue
        if current_hunk is None:
            continue
        if raw.startswith("+") and not raw.startswith("+++"):
            current_hunk.add(right_line)
            right_line += 1
        elif raw.startswith(" "):
            current_hunk.add(right_line)
            right_line += 1
        elif raw.startswith("-"):
            continue
        elif raw.startswith("\\"):
            continue
    return hunks


def can_inline(
    hunks: dict[str, list[set[int]]],
    file_path: str,
    line: Any,
    start_line: Any = None,
) -> tuple[bool, int | None]:
    """Return (can_post_inline, validated_start_line_or_None) for a finding's location."""
    path = normalize_path(file_path)
    if not path or path not in hunks:
        return False, None
    if not isinstance(line, int) or isinstance(line, bool) or line < 1:
        return False, None
    for hunk_lines in hunks[path]:
        if line in hunk_lines:
            if (
                isinstance(start_line, int)
                and not isinstance(start_line, bool)
                and 1 <= start_line < line
                and start_line in hunk_lines
            ):
                return True, start_line
            return True, None
    return False, None


def blob_link(repo: str, head: str, file_path: str, line: int = 0, start_line: int = 0) -> str:
    path = normalize_path(file_path)
    if not path:
        return ""
    loc = path
    anchor = ""
    if isinstance(line, int) and line >= 1:
        if isinstance(start_line, int) and 1 <= start_line < line:
            loc = f"{path}:{start_line}-{line}"
            anchor = f"#L{start_line}-L{line}"
        else:
            loc = f"{path}:{line}"
            anchor = f"#L{line}"
    if repo and head:
        url = f"https://github.com/{repo}/blob/{head}/{quote(path, safe='/')}{anchor}"
        return f"[`{loc}`]({url})"
    return f"`{loc}`"


def has_structured_findings(result: dict[str, Any]) -> bool:
    """Return True when findings include structured fields (or there are no open findings and comment is minimal)."""
    findings = result.get("findings") or []
    open_findings = [f for f in findings if f.get("status") != "resolved"]
    if open_findings:
        return any(
            bool((f.get("what_happens") or "").strip() or (f.get("fix") or "").strip() or (f.get("why") or "").strip())
            for f in open_findings
        )
    # No open findings: use deterministic rendering when compatibility/outside_pr is structured or comment is empty/plain.
    if (result.get("compatibility") or "").strip() or (result.get("outside_pr") or "").strip():
        return True
    if findings:
        return all(bool((f.get("resolution") or "").strip()) for f in findings)
    return not (result.get("comment") or "").strip()


def _format_finding_details(f: dict[str, Any], repo: str, head: str, include_where: bool) -> str:
    fid = f.get("id", "F?")
    label = f.get("label", "issue")
    status = (f.get("status") or "open").strip().lower()
    status_tag = " **[escalated]**" if status == "escalated" else ""
    std = (f.get("standard") or "").strip()
    std_part = f" ({std})" if std and std.upper() != "NONE" else ""
    title = (f.get("title") or "").strip()
    header = f"**{fid} — `{label}`{std_part}{status_tag}:** {title}"
    parts = [header]
    if include_where:
        link = blob_link(repo, head, f.get("file", ""), f.get("line") or 0, f.get("start_line") or 0)
        if link:
            parts.append(f"**Where:** {link}")
    what = (f.get("what_happens") or "").strip()
    why = (f.get("why") or "").strip()
    fix = (f.get("fix") or "").strip()
    resolution = (f.get("resolution") or "").strip()
    if what:
        parts.append(f"**What happens:** {what}")
    if why:
        parts.append(f"**Why:** {why}")
    if fix:
        parts.append(f"**Fix:** {fix}")
    if resolution:
        if status == "escalated":
            parts.append(f"**Escalated:** {resolution}")
        elif what or why or fix:
            parts.append(f"**Still open:** {resolution}")
        else:
            parts.append(resolution)
    return "\n\n".join(parts)


def render_review(
    result: dict[str, Any],
    *,
    diff_text: str,
    repo: str,
    head: str,
    footer: str,
    marker: str,
    data_b64: str,
    avatar_mode: str = "off",
    reviewer_provider: str = "",
    number: str = "",
    round_num: str = "1",
    custom_prompt: bool = False,
    prior_inline_ids: set[str] | None = None,
) -> tuple[dict[str, Any], str]:
    """Build (github_review_payload, fallback_issue_comment_body)."""
    avatar_name = resolve_avatar(avatar_mode, reviewer_provider, seed=f"{repo}:{number}:{round_num}:{head}")
    badge = avatar_badge_html(avatar_name)
    tail = f"\n\n{footer}\n<!-- {marker} -->\n<!-- {marker}-head: {head} -->\n<!-- {marker}-data: {data_b64} -->\n"

    if custom_prompt or not has_structured_findings(result):
        raw_comment = (result.get("comment") or result.get("verdict") or "").strip()
        body = f"{badge}{raw_comment}{tail}"
        return {"commit_id": head, "event": "COMMENT", "body": body, "comments": []}, body

    verdict = (result.get("verdict") or "").strip()
    findings = list(result.get("findings") or [])
    hunks = parse_diff_right_hunks(diff_text)
    already_inlined = prior_inline_ids or set()

    open_findings = [f for f in findings if f.get("status") != "resolved"]
    resolved_findings = [f for f in findings if f.get("status") == "resolved"]
    open_findings.sort(key=lambda f: (SEVERITY_ORDER.get(f.get("label", "issue"), 9), f.get("id", "")))

    inline_comments: list[dict[str, Any]] = []
    inlined_indices: set[int] = set()
    body_findings: list[dict[str, Any]] = []

    for idx, f in enumerate(open_findings):
        fid = (f.get("id") or "").strip()
        ok, valid_start = can_inline(hunks, f.get("file", ""), f.get("line"), f.get("start_line"))
        if ok and fid not in already_inlined:
            comment_obj: dict[str, Any] = {
                "path": normalize_path(f["file"]),
                "line": f["line"],
                "side": "RIGHT",
                "body": _format_finding_details(f, repo, head, include_where=False),
            }
            if valid_start is not None:
                comment_obj["start_line"] = valid_start
                comment_obj["start_side"] = "RIGHT"
            inline_comments.append(comment_obj)
            inlined_indices.add(idx)
        else:
            body_findings.append(f)

    def _build_body(expand_all: bool) -> str:
        sections: list[str] = [f"{badge}**{verdict}**"]

        if open_findings:
            summary_lines: list[str] = []
            for idx, f in enumerate(open_findings):
                fid = f.get("id", "F?")
                label = f.get("label", "issue")
                status = (f.get("status") or "open").strip().lower()
                status_part = " **[escalated]**" if status == "escalated" else ""
                title = (f.get("title") or "").strip()
                link = blob_link(repo, head, f.get("file", ""), f.get("line") or 0, f.get("start_line") or 0)
                loc_part = f" · {link}" if link else ""
                suffix = " *(inline)*" if (not expand_all and idx in inlined_indices) else ""
                summary_lines.append(f"- **{fid}** `{label}`{status_part}{loc_part} — {title}{suffix}")
            sections.append("### Open findings\n\n" + "\n".join(summary_lines))

            expanded = open_findings if expand_all else body_findings
            if expanded:
                blocks = [_format_finding_details(f, repo, head, include_where=True) for f in expanded]
                sections.append("\n\n---\n\n".join(blocks))

        if resolved_findings:
            res_lines = []
            for f in resolved_findings:
                fid = f.get("id", "F?")
                label = f.get("label", "issue")
                res = (f.get("resolution") or f.get("title") or "resolved").strip()
                res_lines.append(f"- **{fid}** (`{label}`) — **resolved:** {res}")
            sections.append("### Earlier findings\n\n" + "\n".join(res_lines))

        outside_pr = (result.get("outside_pr") or "").strip()
        if outside_pr:
            sections.append(f"### Outside this PR\n\n{outside_pr}")

        compat = (result.get("compatibility") or "").strip()
        if compat:
            sections.append(f"### Compatibility\n\n{compat}")

        if not expand_all and inline_comments:
            sections.append("_Reply in one PR comment covering each finding ID (`F1`, `F2`, …) to start a new review round._")

        return "\n\n".join(sections) + tail

    review_body = _build_body(expand_all=False)
    fallback_body = _build_body(expand_all=True)
    review_payload = {
        "commit_id": head,
        "event": "COMMENT",
        "body": review_body,
        "comments": inline_comments,
    }
    return review_payload, fallback_body


def main(argv: list[str]) -> int:
    p = argparse.ArgumentParser(description="Render deterministic gaffer review payload.")
    p.add_argument("--result", required=True)
    p.add_argument("--diff", default="")
    p.add_argument("--repo", required=True)
    p.add_argument("--head", required=True)
    p.add_argument("--footer", required=True)
    p.add_argument("--marker", default="gaffer-review")
    p.add_argument("--data-b64", required=True)
    p.add_argument("--avatar", default="off")
    p.add_argument("--reviewer-provider", default="")
    p.add_argument("--number", default="")
    p.add_argument("--round", default="1")
    p.add_argument("--custom-prompt", action="store_true")
    p.add_argument("--prior-inline-ids", default="")
    p.add_argument("--out-review", required=True)
    p.add_argument("--out-fallback", required=True)
    args = p.parse_args(argv)

    with open(args.result, encoding="utf-8") as f:
        result = json.load(f)
    diff_text = ""
    if args.diff and os.path.isfile(args.diff):
        with open(args.diff, encoding="utf-8", errors="replace") as f:
            diff_text = f.read()
    prior_inline_ids: set[str] = set()
    if args.prior_inline_ids and os.path.isfile(args.prior_inline_ids):
        with open(args.prior_inline_ids, encoding="utf-8") as f:
            prior_inline_ids = {line.strip() for line in f if line.strip()}

    review_payload, fallback_body = render_review(
        result,
        diff_text=diff_text,
        repo=args.repo,
        head=args.head,
        footer=args.footer,
        marker=args.marker,
        data_b64=args.data_b64,
        avatar_mode=args.avatar,
        reviewer_provider=args.reviewer_provider,
        number=args.number,
        round_num=args.round,
        custom_prompt=args.custom_prompt,
        prior_inline_ids=prior_inline_ids,
    )
    with open(args.out_review, "w", encoding="utf-8") as f:
        json.dump(review_payload, f)
    with open(args.out_fallback, "w", encoding="utf-8") as f:
        f.write(fallback_body)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
