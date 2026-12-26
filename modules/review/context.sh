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
gh api "repos/$repo/pulls/$number/reviews" --paginate | jq -s 'add // []' > "$out/reviews.json"
gh api "repos/$repo/pulls/$number/comments" --paginate | jq -s 'add // []' > "$out/review-comments.json"

# Comments and PR reviews carrying the review marker on their own line from
# github-actions[bot], the configured GitHub App bot (GAFFER_BOT_LOGIN), or the
# repo owner are labelled "reviewer" (along with inline comments attached to those
# reviews) so the model distinguishes prior review rounds from author replies.
bot_login=${GAFFER_BOT_LOGIN:-github-actions[bot]}
jq -rs --arg owner "${repo%%/*}" --arg bot "$bot_login" --arg marker "$marker" '
  def is_trusted:
    (.user.login == "github-actions[bot]" or .user.login == $bot or .user.login == $owner);
  def has_marker:
    ((.body // "") | test("(?m)^<!-- " + $marker));

  (.[0] // []) as $issue_comments |
  (.[1] // []) as $reviews |
  (.[2] // []) as $inline_comments |
  ([$reviews[] | select(is_trusted and has_marker) | .id]) as $reviewer_review_ids |

  (
    [$issue_comments[] | {
      ts: (.created_at // ""),
      who: (if is_trusted and has_marker then "reviewer" else (.user.login // "unknown") end),
      loc: "",
      body: (.body // "")
    }] +
    [$reviews[] | select((.submitted_at // "") != "" and ((.body // "") | length) > 0) | {
      ts: .submitted_at,
      who: (if is_trusted and has_marker then "reviewer" else (.user.login // "unknown") end),
      loc: " (review)",
      body: (.body // "")
    }] +
    [$inline_comments[] | select(((.body // "") | length) > 0) | {
      ts: (.created_at // ""),
      who: (if is_trusted and (.pull_request_review_id as $rid | ($reviewer_review_ids | index($rid)) != null)
            then "reviewer" else (.user.login // "unknown") end),
      loc: " (inline `\(.path):\(.line // .original_line // "?")`)",
      body: (.body // "")
    }]
  )
  | sort_by(.ts)
  | .[]
  | "### \(.who)\(.loc) at \(.ts)\n\n\(.body)\n\n---\n"
' "$out/comments.json" "$out/reviews.json" "$out/review-comments.json" > "$out/thread.md"

earlier=$(jq -s --arg owner "${repo%%/*}" --arg bot "$bot_login" --arg marker "$marker" '
  ((.[0] // []) + [(.[1] // [])[] | select((.submitted_at // "") != "")]) |
  [.[] | select((.user.login == "github-actions[bot]" or .user.login == $bot or .user.login == $owner)
                and ((.body // "") | test("(?m)^<!-- " + $marker + " -->\\s*$")))] | length
' "$out/comments.json" "$out/reviews.json")
echo $((earlier + 1)) > "$out/round.txt"

# Record finding IDs already posted inline in prior trusted reviews so later rounds
# carry them over in the review body rather than opening duplicate inline threads.
jq -rs --arg owner "${repo%%/*}" --arg bot "$bot_login" --arg marker "$marker" '
  def is_trusted:
    (.user.login == "github-actions[bot]" or .user.login == $bot or .user.login == $owner);
  def has_marker:
    ((.body // "") | test("(?m)^<!-- " + $marker));

  (.[0] // []) as $reviews |
  (.[1] // []) as $inline_comments |
  ([$reviews[] | select(is_trusted and has_marker) | .id]) as $reviewer_review_ids |
  [
    $inline_comments[]
    | select(is_trusted and (.pull_request_review_id as $rid | ($reviewer_review_ids | index($rid)) != null))
    | (.body // "")
    | [scan("^\\*\\*(F[0-9]+)\\b")][0][0]
    | select(. != null)
  ] | unique | .[]
' "$out/reviews.json" "$out/review-comments.json" > "$out/prior-inline-ids.txt"

printf 'number=%s\nhead=%s\ntier=%s\nround=%s\nsame_repo=%s\n' \
  "$number" \
  "$(jq -r .headRefOid "$out/pr.json")" \
  "$(cat "$out/tier.txt")" \
  "$(cat "$out/round.txt")" \
  "$(jq -r .sameRepo "$out/pr.json")"
