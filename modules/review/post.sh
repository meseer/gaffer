#!/usr/bin/env bash
# Posts one review round's result on the PR and sets the commit status:
# the only writes a round makes to GitHub.
#
#   NUMBER=250 HEAD=<sha> TIER=normal ROUND=1 MODEL=gemini-4-neon-medium \
#   AUTHOR_PROVIDER=claude REVIEWER_PROVIDER=antigravity \
#   MARKER=gaffer-review STATUS_CONTEXT=review USAGE='12 turns · 45k uncached · 32s' \
#   RESULT=result.json modules/review/post.sh
#
# Exits 1 when the round failed or left a blocking/issue/question finding open.

set -euo pipefail

: "${NUMBER:?}" "${HEAD:?}" "${TIER:?}" "${ROUND:?}" "${MODEL:?}"
here=$(cd "$(dirname "$0")" && pwd)
marker=${MARKER:-gaffer-review}
status_context=${STATUS_CONTEXT:-review}
author_provider=${AUTHOR_PROVIDER:-}
reviewer_provider=${REVIEWER_PROVIDER:-}
avatar_mode=${AVATAR_MODE:-off}
diff_file=${DIFF_FILE:-}
custom_prompt=${CUSTOM_PROMPT:-false}
prior_inline_ids_file=${PRIOR_INLINE_IDS_FILE:-}
repo=${GITHUB_REPOSITORY:-$(git remote get-url origin | sed -E 's#\.git$##; s#.*[/:]([^/]+/[^/]+)$#\1#')}
target=${TARGET_URL:-https://github.com/$repo/pull/$NUMBER}

# A push after this round started owns the status now.
current=$(gh api "repos/$repo/pulls/$NUMBER" --jq .head.sha)
if [ "$current" != "$HEAD" ]; then
  echo "PR #$NUMBER moved to ${current:0:7} after this round started on ${HEAD:0:7}; a newer round reports instead."
  exit 0
fi

post_issue_comment() {
  local file=$1
  if [ -n "${BODY_FILE:-}" ]; then
    cp "$file" "$BODY_FILE"
  else
    url=$(gh api "repos/$repo/issues/$NUMBER/comments" -F body=@"$file" --jq .html_url)
    if [ -n "${POSTED:-}" ]; then echo "$url" > "$POSTED"; fi
  fi
}

post_pr_review() {
  local payload_file=$1
  local fallback_file=$2
  if [ -n "${BODY_FILE:-}" ]; then
    cp "$fallback_file" "$BODY_FILE"
    if [ -n "${REVIEW_PAYLOAD_FILE:-}" ]; then
      cp "$payload_file" "$REVIEW_PAYLOAD_FILE"
    fi
    return 0
  fi
  local err_file
  err_file=$(mktemp)
  if url=$(gh api --method POST "repos/$repo/pulls/$NUMBER/reviews" --input "$payload_file" --jq .html_url 2>"$err_file"); then
    rm -f "$err_file"
    if [ -n "${POSTED:-}" ]; then echo "$url" > "$POSTED"; fi
    return 0
  fi
  echo "Warning: PR review API failed ($(cat "$err_file")); falling back to issue comment." >&2
  rm -f "$err_file"
  post_issue_comment "$fallback_file"
}

set_status() {
  [ -z "${BODY_FILE:-}" ] || return 0
  gh api "repos/$repo/statuses/$HEAD" -f context="$status_context" \
    -f state="$1" -f description="$2" -f target_url="$target" >/dev/null
}

author_note=""
if [ -z "$author_provider" ]; then
  author_note=" · author: unknown"
elif [ -n "$reviewer_provider" ] && [ "$reviewer_provider" = "$author_provider" ]; then
  author_note=" · same-provider review (author: $author_provider)"
fi

footer="<sub>Round $ROUND · $TIER tier · $MODEL · ${HEAD:0:7} · ${USAGE:-usage unavailable}${author_note}</sub>"
head_line="<!-- ${marker}-head: $HEAD -->"
body=$(mktemp)
review_json=$(mktemp)
fallback_body=$(mktemp)
trap 'rm -f "$body" "$review_json" "$fallback_body"' EXIT

if [ -z "${RESULT:-}" ] || ! jq -e '(.verdict | type) == "string" and (.findings | type) == "array"
                                     and (.comment | type) == "string"' "$RESULT" >/dev/null 2>&1; then
  why="${WHY:-no result}"
  owner="${repo%%/*}"
  next_step="Re-run the workflow."
  case "$why" in
    *"claude=no token (Dependabot PR has no Actions secrets)"*)
      next_step="GitHub withholds Actions secrets from Dependabot \`pull_request\` runs. Add \`CLAUDE_CODE_OAUTH_TOKEN\` to Dependabot secrets (\`gh secret set CLAUDE_CODE_OAUTH_TOKEN --app dependabot -R $repo\`) or have the repository owner (\`$owner\`) comment on this PR to trigger a review via \`issue_comment\`."
      ;;
    *"claude=no token (fork PR has no Actions secrets)"*)
      next_step="GitHub withholds Actions secrets from fork \`pull_request\` runs and self-hosted runners are skipped on forks. Review this PR manually or have the repository owner (\`$owner\`) comment on this PR after verifying the diff to trigger a review via \`issue_comment\`."
      ;;
    *"claude=no token"*)
      next_step="Configure \`CLAUDE_CODE_OAUTH_TOKEN\` (run \`gaffer auth claude $repo\` or \`gh secret set CLAUDE_CODE_OAUTH_TOKEN -R $repo\`) or install and log in \`claude\` on a self-hosted runner, then re-run the workflow."
      ;;
    *"claude=not logged in"*)
      next_step="Sign in \`claude\` on the self-hosted runner (\`sudo -u ci claude login\`) or set \`CLAUDE_CODE_OAUTH_TOKEN\` (\`gaffer auth claude $repo\`), then re-run the workflow."
      ;;
  esac
  printf '<!-- %s-failed -->\n\n%s\n\n%s\n%s\n' "$marker" \
    "The review did not finish ($why), so this PR has not been reviewed. $next_step" \
    "$footer" "$head_line" > "$body"
  post_issue_comment "$body"
  set_status error "The review did not finish"
  exit 1
fi

# Portable base64 without line wraps (works on both GNU coreutils and macOS BSD base64).
data=$(jq -c \
  --arg tier "$TIER" \
  --arg model "$MODEL" \
  --arg head "$HEAD" \
  --argjson round "$ROUND" \
  --arg author_provider "$author_provider" \
  --arg reviewer_provider "$reviewer_provider" \
  '{tier: $tier, model: $model, head: $head, round: $round, author_provider: $author_provider, reviewer_provider: $reviewer_provider, verdict: .verdict, findings: .findings}' \
  "$RESULT" \
  | python3 -c 'import base64, sys; sys.stdout.write(base64.b64encode(sys.stdin.buffer.read()).decode("ascii"))')

render_args=(
  --result "$RESULT"
  --diff "$diff_file"
  --repo "$repo"
  --head "$HEAD"
  --footer "$footer"
  --marker "$marker"
  --data-b64 "$data"
  --avatar "$avatar_mode"
  --reviewer-provider "$reviewer_provider"
  --number "$NUMBER"
  --round "$ROUND"
  --prior-inline-ids "$prior_inline_ids_file"
  --out-review "$review_json"
  --out-fallback "$fallback_body"
)
if [ "$custom_prompt" = "true" ]; then
  render_args+=(--custom-prompt)
fi
python3 "$here/render.py" "${render_args[@]}"

post_pr_review "$review_json" "$fallback_body"

if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  jq -r '"**\(.verdict)**"' "$RESULT" >> "$GITHUB_STEP_SUMMARY"
fi

# blocking, issue, and question hold merge until resolved; suggestions never hold a PR.
held='[.findings[] | select(.status != "resolved" and .label != "suggestion")]'
open=$(jq "$held | length" "$RESULT")
if [ "$open" -gt 0 ]; then
  jq -r "$held | .[] | \"::error::\(.id) \(.label) (\(.standard)), \(.status): \(.title)\"" "$RESULT"
  set_status failure "$open open: $(jq -r "$held | map(.id) | join(\", \")" "$RESULT" | cut -c1-120)"
  exit 1
fi
set_status success "$(jq -r .verdict "$RESULT" | cut -c1-120)"
