#!/usr/bin/env bash
# Writes review round inputs for one PR into an output directory and prints
# number=, head=, tier=, round=, and same_repo= lines for the caller.
#
#   MARKER=gaffer-review TIER_SCRIPT=path/to/tier.sh \
#     modules/review/context.sh <pr-number> <out-dir>

set -euo pipefail

number=$1
out=$2
here=$(cd "$(dirname "$0")" && pwd)
marker=${MARKER:-gaffer-review}
tier_script=${TIER_SCRIPT:-$here/default-tier.sh}
# REST only: works consistently across GitHub Actions and constrained proxies.
repo=${GITHUB_REPOSITORY:-$(git remote get-url origin | sed -E 's#\.git$##; s#.*[/:]([^/]+/[^/]+)$#\1#')}

mkdir -p "$out"

gh api "repos/$repo/pulls/$number" | jq --arg repo "$repo" '{
  number,
  title,
  body,
  baseRefName: .base.ref,
  headRefName: .head.ref,
  headRefOid: .head.sha,
  labels: [(.labels // [])[].name],
  sameRepo: ((.head.repo.full_name // "") == $repo),
  state: (.state | ascii_upcase)
}' > "$out/pr.json"
if [ "$(jq -r .state "$out/pr.json")" != OPEN ]; then
  echo "PR #$number is not open." >&2
  exit 1
fi

gh api "repos/$repo/pulls/$number/files" --paginate --jq '.[].filename' > "$out/files.txt"
gh api "repos/$repo/pulls/$number/commits" --paginate | jq -s 'add // []' > "$out/commits.json"
gh api "repos/$repo/pulls/$number" -H "Accept: application/vnd.github.diff" > "$out/diff.patch"
bash "$tier_script" < "$out/files.txt" > "$out/tier.txt"

gh api "repos/$repo/issues/$number/comments" --paginate | jq -s 'add // []' > "$out/comments.json"

# Comments carrying the review marker on their own line from github-actions[bot],
# the configured GitHub App bot (GAFFER_BOT_LOGIN), or the repo owner are labelled
# "reviewer" so the model distinguishes prior review rounds from author replies.
bot_login=${GAFFER_BOT_LOGIN:-github-actions[bot]}
jq -r --arg owner "${repo%%/*}" --arg bot "$bot_login" --arg marker "$marker" '.[] |
  (if (.user.login == "github-actions[bot]" or .user.login == $bot or .user.login == $owner)
      and (.body | test("(?m)^<!-- " + $marker))
   then "reviewer" else .user.login end) as $who |
  "### \($who) at \(.created_at)\n\n\(.body)\n\n---\n"' "$out/comments.json" > "$out/thread.md"

earlier=$(jq --arg owner "${repo%%/*}" --arg bot "$bot_login" --arg marker "$marker" '
  [.[] | select((.user.login == "github-actions[bot]" or .user.login == $bot or .user.login == $owner)
                and (.body | test("(?m)^<!-- " + $marker + " -->\\s*$")))] | length
' "$out/comments.json")
echo $((earlier + 1)) > "$out/round.txt"

printf 'number=%s\nhead=%s\ntier=%s\nround=%s\nsame_repo=%s\n' \
  "$number" \
  "$(jq -r .headRefOid "$out/pr.json")" \
  "$(cat "$out/tier.txt")" \
  "$(cat "$out/round.txt")" \
  "$(jq -r .sameRepo "$out/pr.json")"
