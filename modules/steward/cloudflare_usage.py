#!/usr/bin/env python3
"""Optional Cloudflare usage analytics for the weekly steward (stdlib-only, Python 3.9+).

Requires CLOUDFLARE_ANALYTICS_TOKEN and a configured Cloudflare account ID.
When either is absent, returns `{"unavailable": "..."}` cleanly so the steward
still produces its weekly codebase health report.
"""

from __future__ import annotations

import datetime
import http.client
import json
import os
import re
import sys
import urllib.request

GRAPHQL = "https://api.cloudflare.com/client/v4/graphql"
TOKEN_ENV = "CLOUDFLARE_ANALYTICS_TOKEN"
TOP_QUERIES = 20

# Workers Free daily limits (UTC).
LIMITS = {
    "worker_requests": 100_000,
    "d1_rows_read": 5_000_000,
    "d1_rows_written": 100_000,
    "queue_operations": 10_000,
    "kv_reads": 100_000,
    "kv_writes": 1_000,
}

DAILY = """
query($account: String!, $from: Date!, $to: Date!) { viewer { accounts(filter: { accountTag: $account }) {
  workers: workersInvocationsAdaptive(limit: 2000, filter: { date_geq: $from, date_leq: $to }) {
    sum { requests errors } dimensions { date scriptName } }
  d1: d1AnalyticsAdaptiveGroups(limit: 100, filter: { date_geq: $from, date_leq: $to }) {
    sum { rowsRead rowsWritten } dimensions { date } }
  queues: queueMessageOperationsAdaptiveGroups(limit: 1000, filter: { date_geq: $from, date_leq: $to }) {
    sum { billableOperations } dimensions { date } }
  kv: kvOperationsAdaptiveGroups(limit: 1000, filter: { date_geq: $from, date_leq: $to }) {
    sum { requests } dimensions { date actionType } }
} } }
"""

QUERIES = """
query($account: String!, $from: Time!, $to: Time!) { viewer { accounts(filter: { accountTag: $account }) {
  d1QueriesAdaptiveGroups(limit: 5000, filter: { datetimeHour_geq: $from, datetimeHour_leq: $to }) {
    count sum { rowsRead rowsWritten } dimensions { query } }
} } }
"""


class Unavailable(Exception):
    pass


def ask(query: str, variables: dict, token: str, account_id: str) -> dict:
    body = json.dumps({"query": query, "variables": variables}).encode()
    request = urllib.request.Request(
        GRAPHQL,
        body,
        {"Authorization": f"Bearer {token}", "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(request, timeout=60) as response:
            answer = json.load(response)
    except (OSError, http.client.HTTPException, ValueError) as e:
        raise Unavailable(f"Cloudflare analytics did not answer: {e}") from e
    return extract_account(answer, account_id)


def extract_account(answer, account_id: str) -> dict:
    if not isinstance(answer, dict):
        raise Unavailable("Cloudflare analytics answered something that is not a GraphQL response.")
    if answer.get("errors"):
        raise Unavailable(
            "Cloudflare refused the query: "
            + "; ".join(str(e.get("message", "?")) for e in answer["errors"])[:500]
        )
    accounts = ((answer.get("data") or {}).get("viewer") or {}).get("accounts") or []
    if not accounts:
        raise Unavailable(f"The token sees no account {account_id}: it is scoped to another account.")
    return accounts[0]


def weeks(today: datetime.date) -> dict[str, tuple[str, str]]:
    """The seven complete UTC days before today, and the seven before those."""
    end = today - datetime.timedelta(days=1)
    return {
        "this": ((end - datetime.timedelta(days=6)).isoformat(), end.isoformat()),
        "last": ((end - datetime.timedelta(days=13)).isoformat(), (end - datetime.timedelta(days=7)).isoformat()),
    }


def daily(raw: dict) -> dict[str, dict]:
    days: dict[str, dict] = {}

    def day(date: str) -> dict:
        return days.setdefault(
            date,
            {
                "worker_requests": 0,
                "worker_errors": 0,
                "requests_by_script": {},
                "d1_rows_read": 0,
                "d1_rows_written": 0,
                "queue_operations": 0,
                "kv_reads": 0,
                "kv_writes": 0,
            },
        )

    for row in raw.get("workers", []):
        d, script = day(row["dimensions"]["date"]), row["dimensions"]["scriptName"]
        d["worker_requests"] += row["sum"]["requests"]
        d["worker_errors"] += row["sum"]["errors"]
        d["requests_by_script"][script] = d["requests_by_script"].get(script, 0) + row["sum"]["requests"]
    for row in raw.get("d1", []):
        d = day(row["dimensions"]["date"])
        d["d1_rows_read"] += row["sum"]["rowsRead"]
        d["d1_rows_written"] += row["sum"]["rowsWritten"]
    for row in raw.get("queues", []):
        day(row["dimensions"]["date"])["queue_operations"] += row["sum"]["billableOperations"]
    for row in raw.get("kv", []):
        field = {"read": "kv_reads", "write": "kv_writes"}.get(row["dimensions"]["actionType"])
        if field:
            day(row["dimensions"]["date"])[field] += row["sum"]["requests"]
    return dict(sorted(days.items()))


def in_week(days: dict[str, dict], week: tuple[str, str]) -> dict[str, dict]:
    return {date: d for date, d in days.items() if week[0] <= date <= week[1]}


def peaks(days: dict[str, dict]) -> dict[str, dict]:
    out = {}
    for field, limit in LIMITS.items():
        if not days:
            continue
        date, d = max(days.items(), key=lambda kv: kv[1][field])
        out[field] = {
            "date": date,
            "value": d[field],
            "limit": limit,
            "percent": round(100 * d[field] / limit, 1),
        }
    return out


def api_requests(days: dict[str, dict], api_script: str) -> int:
    if api_script:
        return sum(d["requests_by_script"].get(api_script, 0) for d in days.values())
    return sum(d["worker_requests"] for d in days.values())


def ratios(days: dict[str, dict], api_script: str) -> dict[str, float | int | None]:
    api = api_requests(days, api_script)
    total = lambda field: sum(d[field] for d in days.values())  # noqa: E731
    per = lambda field: round(total(field) / api, 1) if api else None  # noqa: E731
    return {
        "api_requests": api,
        "d1_rows_read_per_api_request": per("d1_rows_read"),
        "d1_rows_written_per_api_request": per("d1_rows_written"),
        "queue_operations_per_day": round(total("queue_operations") / len(days)) if days else None,
    }


def normalise(sql: str) -> str:
    return re.sub(r"\s+", " ", sql).strip()


def by_query(rows: list[dict]) -> dict[str, dict]:
    out: dict[str, dict] = {}
    for row in rows:
        q = out.setdefault(normalise(row["dimensions"]["query"]), {"calls": 0, "rows_read": 0, "rows_written": 0})
        q["calls"] += row["count"]
        q["rows_read"] += row["sum"]["rowsRead"]
        q["rows_written"] += row["sum"]["rowsWritten"]
    return out


def queries(this: dict[str, dict], last: dict[str, dict], api: dict[str, int]) -> list[dict]:
    def heaviest(week: dict[str, dict]) -> list[str]:
        by = lambda field: sorted(week, key=lambda q: -week[q][field])[:TOP_QUERIES]  # noqa: E731
        return by("rows_read") + by("rows_written")

    def figures(q: dict | None, requests: int) -> dict | None:
        if not q:
            return None
        return {
            **q,
            "rows_read_per_call": round(q["rows_read"] / q["calls"]) if q["calls"] else None,
            "calls_per_1k_api_requests": round(1000 * q["calls"] / requests, 2) if requests else None,
        }

    chosen = list(dict.fromkeys(heaviest(this) + heaviest(last)))
    rows = [
        {"query": q[:400], "this": figures(this.get(q), api["this"]), "last": figures(last.get(q), api["last"])}
        for q in chosen
    ]
    return sorted(rows, key=lambda r: -((r["this"] or {}).get("rows_read", 0)))


def summarise(
    raw_daily: dict,
    raw_this: list[dict],
    raw_last: list[dict],
    span: dict[str, tuple[str, str]],
    api_script: str = "",
) -> dict:
    days = daily(raw_daily)
    week = {name: in_week(days, span[name]) for name in span}
    api = {name: api_requests(week[name], api_script) for name in span}
    return {
        "weeks": span,
        "limits": LIMITS,
        "daily": days,
        "peaks": {name: peaks(week[name]) for name in span},
        "ratios": {name: ratios(week[name], api_script) for name in span},
        "queries": queries(by_query(raw_this), by_query(raw_last), api),
        "note": "UTC days. Cloudflare samples busy datasets, so counts are estimates; compare ratios, not single requests.",
    }


def collect(
    account_id: str = "",
    api_script: str = "",
    today: datetime.date | None = None,
    env=os.environ,
) -> dict:
    account_id = (account_id or env.get("STEWARD_CLOUDFLARE_ACCOUNT") or "").strip()
    api_script = (api_script or env.get("STEWARD_CLOUDFLARE_API_SCRIPT") or "").strip()
    token = (env.get(TOKEN_ENV) or "").strip()
    if not account_id:
        return {"unavailable": "Cloudflare analytics not configured (set steward.cloudflare_account to enable)."}
    if not token:
        return {"unavailable": f"No {TOKEN_ENV} secret: the steward cannot read Cloudflare analytics."}
    span = weeks(today or datetime.datetime.now(datetime.timezone.utc).date())
    try:
        raw_daily = ask(DAILY, {"account": account_id, "from": span["last"][0], "to": span["this"][1]}, token, account_id)
        raw = {
            name: ask(QUERIES, {"account": account_id, "from": f"{a}T00:00:00Z", "to": f"{b}T23:00:00Z"}, token, account_id)[
                "d1QueriesAdaptiveGroups"
            ]
            for name, (a, b) in span.items()
        }
    except Unavailable as e:
        return {"unavailable": str(e)}
    return summarise(raw_daily, raw["this"], raw["last"], span, api_script=api_script)


if __name__ == "__main__":
    json.dump(collect(), sys.stdout, indent=2)
    print()
