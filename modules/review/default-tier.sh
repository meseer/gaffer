#!/usr/bin/env bash
# Default zero-config risk tier classifier: prints high, normal, or light from
# changed paths on stdin (one per line). Highest tier touched wins.
#
# Optional newline-separated glob overrides via env:
#   HIGH_RISK_GLOBS  extra fnmatch-style patterns forced to `high`
#   LIGHT_GLOBS      extra fnmatch-style patterns kept at `light`
#
# Caller repos can also supply `.github/review/tier.sh` on `main` to take full control.

set -euo pipefail

tier=light

matches_extra() {
  local path=$1 globs=$2 line
  [[ -n "$globs" ]] || return 1
  while IFS= read -r line; do
    line=${line#"${line%%[![:space:]]*}"}
    line=${line%"${line##*[![:space:]]}"}
    [[ -z "$line" || "$line" == \#* ]] && continue
    # shellcheck disable=SC2053
    if [[ "$path" == $line ]]; then
      return 0
    fi
  done <<< "$globs"
  return 1
}

while IFS= read -r path; do
  [[ -z "$path" ]] && continue

  if matches_extra "$path" "${HIGH_RISK_GLOBS:-}"; then
    echo high
    exit 0
  fi

  if matches_extra "$path" "${LIGHT_GLOBS:-}"; then
    continue
  fi

  case "$path" in
    # Always high: CI/CD workflows, reusable actions, review security gates, migrations.
    .github/* | actions/* | modules/review/agy_gate.py | *migrations*/* | *.sql)
      echo high
      exit 0 ;;

    # Light: documentation, markdown, tests, benchmarks (checked before broad
    # name patterns like *auth* so test/auth.test.ts stays light).
    *.md | docs/* | */docs/* | \
    test/* | tests/* | */test/* | */tests/* | \
    *.test.* | *.spec.* | *_test.* | test_*.py | measure/*)
      ;;

    # High: contracts, infra/deploy config, auth/crypto/session code, app manifests.
    *openapi*.yaml | *openapi*.yml | *openapi*.json | *.tsp | contract/* | \
    *wrangler*.json | *wrangler*.jsonc | *wrangler*.toml | \
    Dockerfile* | docker-compose* | terraform/* | *.tf | \
    *auth* | *security* | *crypto* | *token* | *session* | *secret* | \
    scripts/deploy* | scripts/admin* | scripts/release* | admin/* | \
    *AndroidManifest.xml | *Info.plist | *.entitlements)
      echo high
      exit 0 ;;

    *)
      tier=normal ;;
  esac
done

echo "$tier"
