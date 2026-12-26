#!/usr/bin/env python3
"""Generic codebase metrics & area auto-discovery for any git repository."""

from __future__ import annotations

import collections
import datetime
import subprocess
from pathlib import Path

CODE_EXTS = (
    ".py", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
    ".go", ".rs", ".kt", ".kts", ".swift", ".java", ".rb",
    ".sh", ".sql", ".tsp", ".c", ".h", ".cpp", ".hpp",
)
TOOLING_ROOTS = (".github", "scripts", "tools", "actions")


def is_test_path(path: str) -> bool:
    parts = path.lower().split("/")
    name = parts[-1]
    if any(p in ("test", "tests", "__tests__") for p in parts[:-1]):
        return True
    return (
        name.startswith("test_")
        or ".test." in name
        or ".spec." in name
        or "_test." in name
    )


def is_tooling_path(path: str) -> bool:
    top = path.split("/", 1)[0]
    return top in TOOLING_ROOTS and not is_test_path(path)


def module_of(path: str) -> str:
    parts = path.split("/")
    if len(parts) == 1:
        return "(root)"
    if len(parts) >= 3 and parts[0] in ("src", "internal", "modules", "packages", "apps", "plugins", "actions"):
        return "/".join(parts[:2])
    return parts[0]


def tracked_files(root: Path) -> list[str]:
    out = subprocess.run(
        ["git", "ls-files"],
        cwd=root,
        check=True,
        capture_output=True,
        text=True,
    ).stdout
    return [line.strip() for line in out.splitlines() if line.strip()]


def count_lines(path: Path) -> int:
    try:
        with path.open("rb") as f:
            return sum(1 for _ in f)
    except OSError:
        return 0


def measure_repo(root: Path, today: datetime.date | None = None) -> dict:
    """Measure tracked source, test, tooling, and doc files across `root`."""
    files = tracked_files(root)
    source_files: dict[str, int] = {}
    tooling_files: dict[str, int] = {}
    test_count = 0
    doc_count = 0
    modules: collections.Counter[str] = collections.Counter()
    tooling_modules: collections.Counter[str] = collections.Counter()

    for rel in files:
        lower = rel.lower()
        if lower.endswith(".md"):
            doc_count += 1
            continue
        if not lower.endswith(CODE_EXTS) or lower.endswith(".d.ts"):
            continue
        if is_test_path(rel):
            test_count += 1
            continue
        n = count_lines(root / rel)
        if is_tooling_path(rel):
            tooling_files[rel] = n
            tooling_modules[module_of(rel)] += n
        else:
            source_files[rel] = n
            modules[module_of(rel)] += n

    return {
        "date": (today or datetime.date.today()).isoformat(),
        "source_files": len(source_files),
        "source_lines": sum(source_files.values()),
        "lines_by_module": dict(modules.most_common()),
        "largest_files": dict(sorted(source_files.items(), key=lambda kv: (-kv[1], kv[0]))[:12]),
        "tooling_files": len(tooling_files),
        "tooling_lines": sum(tooling_files.values()),
        "tooling_by_module": dict(tooling_modules.most_common()),
        "largest_tooling_files": dict(sorted(tooling_files.items(), key=lambda kv: (-kv[1], kv[0]))[:8]),
        "test_files": test_count,
        "doc_files": doc_count,
    }


def auto_areas(root: Path) -> list[dict]:
    """Build a deterministic area rotation from top-level directories when no areas are configured."""
    files = tracked_files(root)
    buckets: collections.OrderedDict[str, list[str]] = collections.OrderedDict()
    tooling_paths: list[str] = []
    for rel in sorted(files):
        top = rel.split("/", 1)[0]
        if "/" not in rel:
            continue
        if top in (".github", "docs", "scripts", "tools"):
            if top not in tooling_paths:
                tooling_paths.append(top)
            continue
        if rel.lower().endswith(CODE_EXTS) and not is_test_path(rel):
            buckets.setdefault(top, [])
    areas = [{"name": top, "paths": [top]} for top in buckets]
    if tooling_paths:
        areas.append({"name": "Tooling, CI and docs", "paths": tooling_paths})
    if not areas:
        areas.append({"name": "Repository", "paths": ["."]})
    return areas
