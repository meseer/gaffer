"""Steward tracker factory (GitHub Issues default; Linear when configured)."""

from __future__ import annotations

import os

from . import base
from .github import GitHubTracker
from .linear import LinearTracker


def build_tracker(cfg: dict, env=os.environ):
    mode = cfg.get("resolved_tracker") or cfg.get("tracker") or "auto"
    if mode == "auto":
        mode = "linear" if (env.get("LINEAR_CLIENT_ID") and env.get("LINEAR_CLIENT_SECRET")) else "github"
    if mode == "linear":
        return LinearTracker(
            team_key=cfg.get("linear_team") or "",
            project_name=cfg.get("linear_project") or "Codebase health",
            env=env,
        )
    if mode == "github":
        return GitHubTracker(repo=env.get("GH_REPO") or env.get("GITHUB_REPOSITORY"))
    raise ValueError(f"Unsupported steward tracker {mode!r}")


__all__ = ["GitHubTracker", "LinearTracker", "base", "build_tracker"]
