#!/usr/bin/env bash
# Default zero-config risk tier classifier: prints high, normal, or light from
# changed paths on stdin (one per line). Highest tier touched wins.
#
# Optional newline-separated glob overrides via env (or `.github/gaffer.yml`):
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

# Word-boundary regex for security/access-control filenames so short words like
# `rls`, `lock`, and `key` do not match `urls.ts`, `clock.ts`, `blocks/`, or `keyboard.ts`.
HIGH_WORD_RE='(^|[/._-])(auth|oauth|security|crypto|encrypt|decrypt|cipher|token|tokens|session|sessions|secret|secrets|key|keys|lock|backup|invite|invites|permission|permissions|policy|policies|rls)([/._-]|$)'
ISOLATION_RE='(^|[/._-])isolation([/._-]|$)'

while IFS= read -r path; do
  [[ -z "$path" ]] && continue
  lower=$(printf '%s' "$path" | tr '[:upper:]' '[:lower:]')

  if matches_extra "$path" "${HIGH_RISK_GLOBS:-}"; then
    echo high
    exit 0
  fi

  if matches_extra "$path" "${LIGHT_GLOBS:-}"; then
    continue
  fi

  # Always high: CI/CD workflows, reusable actions, database migrations, isolation tests.
  case "$path" in
    .github/* | actions/* | *migrations*/* | *.sql)
      echo high
      exit 0 ;;
  esac
  if [[ "$lower" =~ $ISOLATION_RE ]]; then
    echo high
    exit 0
  fi

  # Light: documentation, markdown, tests, benchmarks (checked before broad
  # word patterns so ordinary unit tests stay light).
  case "$path" in
    *.md | docs/* | */docs/* | \
    test/* | tests/* | */test/* | */tests/* | \
    *.test.* | *.spec.* | *_test.* | test_*.py | measure/*)
      continue ;;
  esac

  # Real dependency lockfiles stay normal rather than tripping the `lock` word stem.
  case "${path##*/}" in
    package-lock.json | npm-shrinkwrap.json | pnpm-lock.yaml | yarn.lock | \
    bun.lock | bun.lockb | Cargo.lock | Gemfile.lock | poetry.lock | uv.lock | \
    composer.lock | Podfile.lock | Package.resolved | go.sum | *.lock)
      tier=normal
      continue ;;
  esac

  # High: contracts, infra/deploy config, app manifests, and security/access-control modules.
  case "$path" in
    *openapi*.yaml | *openapi*.yml | *openapi*.json | *.tsp | contract/* | \
    *wrangler*.json | *wrangler*.jsonc | *wrangler*.toml | \
    Dockerfile* | docker-compose* | terraform/* | *.tf | \
    scripts/deploy* | scripts/admin* | scripts/release* | admin/* | \
    *AndroidManifest.xml | *Info.plist | *.entitlements)
      echo high
      exit 0 ;;
  esac

  if [[ "$lower" =~ $HIGH_WORD_RE ]]; then
    echo high
    exit 0
  fi

  tier=normal
done

echo "$tier"
