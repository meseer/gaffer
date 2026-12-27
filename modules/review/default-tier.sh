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

# Unambiguous security stems match anywhere (case-insensitive), covering camelCase
# and longer forms like authService.ts, authentication.ts, tokenStore.ts, encryption.ts, backups.ts.
HIGH_STEM_RE='(auth|crypt|cipher|token|session|secret|security|permission|policy|policies|invite|backup|passkey|credential)'
# Short stems (`key(s)`, `lock(s)`, `rls`, `sign_in`, `log_in`, `jwt`, `csrf`, `cors`, `csp`, `sso`) use word boundaries
# after splitting camelCase so `keyStore.kt` and `SignIn.tsx` match while `urls.ts`, `clock.ts`, `blocks/`, `keyboard.ts`,
# `logging.ts`, and `lesson.ts` stay normal.
HIGH_WORD_RE='(^|[/._-])(keys?|locks?|rls|sign[_-]?in|log[_-]?in|jwt|csrf|cors|csp|sso)([/._-]|$)'
ISOLATION_RE='(^|[/._-])isolation([/._-]|$)'

while IFS= read -r path; do
  [[ -z "$path" ]] && continue
  # Split camelCase and leading acronyms (e.g. keyStore -> key_Store, JWTVerifier -> JWT_Verifier)
  # then lowercase for word-boundary checks.
  norm=$(printf '%s' "$path" | sed -E 's/([A-Z]+)([A-Z][a-z])/\1_\2/g; s/([a-z0-9])([A-Z])/\1_\2/g' | tr '[:upper:]' '[:lower:]')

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
  if [[ "$norm" =~ $ISOLATION_RE ]]; then
    echo high
    exit 0
  fi

  # Light: documentation, markdown, tests, benchmarks (checked before broad
  # stems so ordinary unit tests stay light).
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

  # High: contracts, infra/deploy config, security headers, app manifests, and security/access-control modules.
  case "$path" in
    *openapi*.yaml | *openapi*.yml | *openapi*.json | *.tsp | contract/* | \
    *wrangler*.json | *wrangler*.jsonc | *wrangler*.toml | \
    _headers | */_headers | \
    Dockerfile* | docker-compose* | terraform/* | *.tf | \
    scripts/deploy* | scripts/admin* | scripts/release* | admin/* | \
    *AndroidManifest.xml | *Info.plist | *.entitlements)
      echo high
      exit 0 ;;
  esac

  if [[ "$norm" =~ $HIGH_STEM_RE ]] || [[ "$norm" =~ $HIGH_WORD_RE ]]; then
    echo high
    exit 0
  fi

  tier=normal
done

echo "$tier"
