#!/usr/bin/env bash
# Cut a self-contained immutable gaffer release tag (e.g. v0.1.0 or v0.1.0-rc1)
# whose internal composite action refs point to that exact tag, so candidates
# can be tested end-to-end on one repo before moving the floating major tag (`v0`, `v1`, ...).
#
# Usage:
#   scripts/release.sh <tag> [--move-major] [--push]
#
# Examples:
#   scripts/release.sh v0.1.0-rc1 --push            # test on one repo via @v0.1.0-rc1
#   scripts/release.sh v0.1.0 --move-major --push   # promote and move floating v0

set -euo pipefail

if [ $# -lt 1 ]; then
  echo "Usage: $0 <tag> [--move-major] [--push]" >&2
  exit 2
fi

tag=$1
shift
move_major=false
do_push=false

while [ $# -gt 0 ]; do
  case "$1" in
    --move-major) move_major=true ;;
    --push) do_push=true ;;
    *) echo "Unknown flag: $1" >&2; exit 2 ;;
  esac
  shift
done

if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "Tag must look like v0.1.0 or v0.1.0-rc1 (got: $tag)" >&2
  exit 2
fi

root=$(git rev-parse --show-toplevel)
cd "$root"

if [ -n "$(git status --porcelain)" ]; then
  echo "Working tree must be clean before cutting a release." >&2
  exit 1
fi

if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  echo "Tag $tag already exists." >&2
  exit 1
fi

orig_ref=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD)
worktree=$(mktemp -d)
cleanup() {
  git worktree remove --force "$worktree" >/dev/null 2>&1 || rm -rf "$worktree"
}
trap cleanup EXIT

git worktree add --detach "$worktree" HEAD >/dev/null

python3 - "$worktree" "$tag" <<'PY'
import glob, os, re, sys

worktree, tag = sys.argv[1], sys.argv[2]
pattern = re.compile(r"(meseer/gaffer/actions/[a-z0-9_-]+)@[^\s\"']+")
for path in sorted(glob.glob(os.path.join(worktree, ".github", "workflows", "*.yml"))):
    with open(path) as f:
        text = f.read()
    updated = pattern.sub(rf"\1@{tag}", text)
    if updated != text:
        with open(path, "w") as f:
            f.write(updated)
    # Fail closed if any internal action reference was not pinned to tag.
    for match in re.finditer(r"meseer/gaffer/actions/[a-z0-9_-]+@([^\s\"']+)", updated):
        if match.group(1) != tag:
            raise SystemExit(f"{path}: unpinned internal action ref {match.group(0)}")
PY

if [ -n "$(git -C "$worktree" status --porcelain)" ]; then
  git -C "$worktree" add .github/workflows/
  git -C "$worktree" commit -q -m "Release $tag (pin internal action refs to @$tag)"
fi

git -C "$worktree" tag -a "$tag" -m "Release $tag"
echo "Created tag $tag at $(git rev-parse --short "$tag") (from $orig_ref)"

if [ "$move_major" = true ]; then
  major="v${tag#v}"
  major="${major%%.*}"
  git tag -f "$major" "$tag^{commit}"
  echo "Moved floating tag $major -> $tag"
fi

if [ "$do_push" = true ]; then
  git push origin "refs/tags/$tag"
  if [ "$move_major" = true ]; then
    git push -f origin "refs/tags/$major"
  fi
fi
