#!/usr/bin/env bash
# Runs in a clean checkout of the default branch, with GH_TOKEN supplied by CI.
set -Eeuo pipefail
tag="${1:?usage: sync-update-catalog.sh ce-vMAJOR.MINOR.PATCH}"
[[ "$tag" =~ ^ce-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || exit 2
repo="${GITHUB_REPOSITORY:-oneprolabs/hypercdr}"
[[ "${GITHUB_ACTIONS:-}" == true ]] || { echo 'Run this script in the dedicated clean GitHub Actions checkout' >&2; exit 2; }
[[ -z "$(git status --porcelain)" ]] || { echo 'Catalog synchronization needs a clean checkout' >&2; exit 2; }
git remote get-url github >/dev/null 2>&1 || git remote add github "https://github.com/${repo}.git"
assets="$(mktemp -d)"
trap 'rm -rf "$assets"' EXIT
download_assets() {
  local version="$1"
  [[ "$version" =~ ^ce-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || { echo 'GitHub latest is not a stable community tag' >&2; return 1; }
  if [[ ! -s "$assets/$version/latest.json.sig" ]]; then
    mkdir -p "$assets/$version"
    gh release download "$version" --repo "$repo" --dir "$assets/$version" --clobber \
      --pattern release-manifest.json --pattern release-manifest.json.sig \
      --pattern latest.json --pattern latest.json.sig
  fi
}
download_assets "$tag"
git config user.name 'github-actions[bot]'
git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
for attempt in 1 2 3; do
  git fetch github main
  git reset --hard github/main
  latest="$(gh api "repos/${repo}/releases/latest" --jq .tag_name)"
  python3 scripts/release/update-catalog.py sync --version "$tag" --latest-tag "$latest" \
    --assets "$assets/$tag" --root updates/community \
    --public-key backend/internal/httpserver/update-public-key.pub
  if [[ "$latest" != "$tag" ]]; then
    download_assets "$latest"
    python3 scripts/release/update-catalog.py sync --version "$latest" --latest-tag "$latest" \
      --assets "$assets/$latest" --root updates/community \
      --public-key backend/internal/httpserver/update-public-key.pub
  fi
  git add updates/community
  if git diff --cached --quiet; then
    test "$(gh api "repos/${repo}/releases/latest" --jq .tag_name)" = "$latest" || continue
    echo 'Update catalog is already synchronized'; exit 0
  fi
  git commit -m "Publish update catalog ${tag} [skip ci]"
  # No force push: another main commit causes a clean replay and revalidation.
  if git push github HEAD:main; then
    if test "$(gh api "repos/${repo}/releases/latest" --jq .tag_name)" = "$latest"; then exit 0; fi
    echo 'GitHub latest changed; reconciling the current latest release' >&2
  fi
  sleep "$attempt"
done
echo 'Update catalog synchronization failed; rerun the sync-updates job or workflow' >&2
exit 1
