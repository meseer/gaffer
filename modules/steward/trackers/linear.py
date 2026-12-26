#!/usr/bin/env python3
"""Linear tracker for the weekly steward (stdlib-only OAuth2 client credentials + GraphQL)."""

from __future__ import annotations

import json
import os
import sys
import time
import urllib.parse
import urllib.request
from pathlib import Path

from . import base

LINEAR_TOKEN_URL = "https://api.linear.app/oauth/token"
LINEAR_GRAPHQL_URL = "https://api.linear.app/graphql"

REPORTS_Q = """
query($name: String!) {
  projects(filter: { name: { eq: $name } }) {
    nodes { id url projectUpdates(first: 100, orderBy: createdAt) { nodes { id createdAt url body } } }
  }
}
"""

OPEN_DEBT_Q = """
query($team: String!, $label: String!, $done: [String!], $filed: String!, $after: String) {
  issues(first: 100, after: $after, filter: {
    team: { key: { eq: $team } }
    or: [
      { labels: { some: { name: { eq: $label } } } }
      { comments: { some: { body: { startsWith: $filed } } } }
    ]
    state: { type: { nin: $done } }
  }) {
    nodes {
      id identifier url title description priority createdAt updatedAt
      state { name type }
      labels { nodes { name } }
      comments(first: 20, orderBy: createdAt) { nodes { body createdAt } }
    }
    pageInfo { hasNextPage endCursor }
  }
}
"""

TEAM_Q = """
query($key: String!) {
  teams(filter: { key: { eq: $key } }) {
    nodes {
      id
      states { nodes { id name } }
      labels(first: 250) { nodes { id name } }
    }
  }
  issueLabels(first: 250) { nodes { id name } }
}
"""

ISSUE_UUID_Q = 'query($id: String!) { issue(id: $id) { id } }'
CREATE_M = 'mutation($input: IssueCreateInput!) { issueCreate(input: $input) { success issue { identifier url } } }'
COMMENT_M = 'mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success } }'
UPDATE_M = 'mutation($id: String!, $input: IssueUpdateInput!) { issueUpdate(id: $id, input: $input) { success } }'
POST_UPDATE_M = 'mutation($input: ProjectUpdateCreateInput!) { projectUpdateCreate(input: $input) { success projectUpdate { url } } }'


class LinearTracker:
    """Signs in as a Linear OAuth app (client_credentials) and reads/writes steward reports & debt."""

    def __init__(self, team_key: str, project_name: str = "Codebase health", env=os.environ):
        self.client_id = (env.get("LINEAR_CLIENT_ID") or "").strip()
        self.client_secret = (env.get("LINEAR_CLIENT_SECRET") or "").strip()
        if not (self.client_id and self.client_secret):
            raise RuntimeError(
                "Linear steward tracker requires LINEAR_CLIENT_ID and LINEAR_CLIENT_SECRET "
                "(mapped from LINEAR_STEWARD_CLIENT_ID and LINEAR_STEWARD_CLIENT_SECRET)."
            )
        self.team_key = team_key.strip()
        if not self.team_key:
            raise RuntimeError("steward.linear_team must be set when using the Linear tracker.")
        self.project_name = project_name.strip() or "Codebase health"
        # Keep token cache inside RUNNER_TEMP on self-hosted runners so Analyse cannot read it.
        base_cache = env.get("RUNNER_TEMP") or env.get("XDG_CACHE_HOME") or str(Path.home() / ".cache")
        self._token_cache = Path(base_cache) / "gaffer-steward-linear-token.json"
        self._meta_loaded = False
        self._team_id = ""
        self._project_id = ""
        self._states: dict[str, str] = {}
        self._labels: dict[str, str] = {}

    def _access_token(self) -> str:
        now = time.time()
        if self._token_cache.is_file():
            try:
                cached = json.loads(self._token_cache.read_text())
                if cached.get("client_id") == self.client_id and float(cached.get("expires_at", 0)) > now + 60:
                    return cached["access_token"]
            except (OSError, ValueError):
                pass
        body = urllib.parse.urlencode({
            "grant_type": "client_credentials",
            "client_id": self.client_id,
            "client_secret": self.client_secret,
            "scope": "read,write,issues:create,comments:create",
        }).encode()
        req = urllib.request.Request(
            LINEAR_TOKEN_URL,
            data=body,
            headers={"Content-Type": "application/x-www-form-urlencoded"},
        )
        with urllib.request.urlopen(req, timeout=30) as resp:
            tok = json.load(resp)
        access = tok["access_token"]
        expires_in = int(tok.get("expires_in", 3600))
        try:
            self._token_cache.parent.mkdir(parents=True, exist_ok=True)
            self._token_cache.write_text(json.dumps({
                "client_id": self.client_id,
                "access_token": access,
                "expires_at": now + expires_in,
            }))
            os.chmod(self._token_cache, 0o600)
        except OSError:
            pass
        return access

    def ask(self, query: str, variables: dict | None = None) -> dict:
        token = self._access_token()
        payload = json.dumps({"query": query, "variables": variables or {}}).encode()
        req = urllib.request.Request(
            LINEAR_GRAPHQL_URL,
            data=payload,
            headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=30) as resp:
            answer = json.load(resp)
        if answer.get("errors"):
            raise RuntimeError("Linear GraphQL error: " + "; ".join(e.get("message", "?") for e in answer["errors"]))
        return answer["data"]

    def _project(self) -> dict:
        found = self.ask(REPORTS_Q, {"name": self.project_name})["projects"]["nodes"]
        if not found:
            raise RuntimeError(f"Linear has no project named {self.project_name!r}.")
        return found[0]

    def prepare(self) -> None:
        self._ensure_meta()

    def _ensure_meta(self) -> None:
        if self._meta_loaded:
            return
        data = self.ask(TEAM_Q, {"key": self.team_key})
        teams = data["teams"]["nodes"]
        if not teams:
            raise RuntimeError(f"Linear has no team with key {self.team_key!r}.")
        team = teams[0]
        states = {s["name"]: s["id"] for s in team["states"]["nodes"]}
        all_labels = {l["name"]: l["id"] for l in data["issueLabels"]["nodes"]}
        all_labels.update({l["name"]: l["id"] for l in team["labels"]["nodes"]})
        missing_labels = [name for name in base.REQUIRED_LABELS if name not in all_labels]
        missing_states = [name for name in base.REQUIRED_STATES if name not in states]
        if missing_labels or missing_states:
            parts = []
            if missing_labels:
                parts.append("missing labels: " + ", ".join(missing_labels))
            if missing_states:
                parts.append("missing states: " + ", ".join(missing_states))
            raise RuntimeError(
                f"Linear team {self.team_key!r} is missing required steward metadata ({'; '.join(parts)})."
            )
        self._team_id = team["id"]
        self._states = states
        self._labels = all_labels
        self._project_id = self._project()["id"]
        self._meta_loaded = True

    def _label_id(self, name: str) -> str:
        if name not in self._labels:
            raise RuntimeError(f"Linear label {name!r} not found for team {self.team_key!r}.")
        return self._labels[name]

    def reports(self) -> list[dict]:
        updates = self._project()["projectUpdates"]["nodes"]
        return sorted(
            (u for u in updates if base.read_data(u["body"]) is not None),
            key=lambda u: u["createdAt"],
            reverse=True,
        )

    def open_debt(self) -> list[dict]:
        out, after = [], None
        while True:
            page = self.ask(
                OPEN_DEBT_Q,
                {"team": self.team_key, "label": base.DEBT, "done": base.DONE, "filed": base.FILED, "after": after},
            )["issues"]
            out += page["nodes"]
            if not page["pageInfo"]["hasNextPage"]:
                return out
            after = page["pageInfo"]["endCursor"]

    def create(self, title: str, body: str, usage: bool = False) -> tuple[str, str]:
        self._ensure_meta()
        given: dict = {
            "teamId": self._team_id,
            "title": title,
            "description": body,
            "stateId": self._states[base.BACKLOG],
            "priority": base.MEDIUM,
        }
        if usage:
            given["labelIds"] = [self._label_id(name) for name in base.USAGE_LABELS]
        else:
            given["projectId"] = self._project_id
            given["labelIds"] = [self._label_id(name) for name in (base.TYPE, base.DEBT)]
        made = self.ask(CREATE_M, {"input": given})["issueCreate"]
        if not made["success"]:
            raise RuntimeError(f"Linear did not create {title!r}.")
        return made["issue"]["identifier"], made["issue"]["url"]

    def comment(self, issue: str, body: str) -> None:
        uuid = self.ask(ISSUE_UUID_Q, {"id": issue})["issue"]["id"]
        if not self.ask(COMMENT_M, {"input": {"issueId": uuid, "body": body}})["commentCreate"]["success"]:
            raise RuntimeError(f"Linear did not comment on {issue}.")

    def update(
        self,
        issue: str,
        *,
        state: str | None = None,
        priority: int | None = None,
        add: str | None = None,
        remove: str | None = None,
    ) -> None:
        self._ensure_meta()
        change: dict = {}
        if state:
            change["stateId"] = self._states[state]
        if priority is not None:
            change["priority"] = priority
        if add:
            change["addedLabelIds"] = [self._label_id(add)]
        if remove:
            change["removedLabelIds"] = [self._label_id(remove)]
        if not self.ask(UPDATE_M, {"id": issue, "input": change})["issueUpdate"]["success"]:
            raise RuntimeError(f"Linear did not update {issue}.")

    def report(self, body: str) -> str:
        self._ensure_meta()
        made = self.ask(POST_UPDATE_M, {"input": {"projectId": self._project_id, "body": body}})["projectUpdateCreate"]
        if not made["success"]:
            raise RuntimeError("Linear did not post the report.")
        return made["projectUpdate"]["url"]
