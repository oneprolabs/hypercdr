#!/usr/bin/env bash
set -euo pipefail

repository="${1:?repository required}"
version="${2:?release version required}"
install_dir=/var/lib/hypercdr
host=192.168.9.159
if [[ "$version" =~ ^ce-v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  tag="$version"
elif [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]{8}$ ]]; then
  tag="v$version"
else
  echo "Invalid release version: $version" >&2
  exit 2
fi
if ! ip -o -4 addr show | awk '{split($4, a, "/"); print a[1]}' | grep -Fx "$host" >/dev/null; then
  echo "This deployment must run on 159 ($host)." >&2
  exit 1
fi
sudo -n test -f "$install_dir/.env"
sudo -n test -x "$install_dir/deploy-blue-green.sh"

assets="$(mktemp -d)"
trap 'rm -rf "$assets"' EXIT
manifest="$assets/release-manifest.json"
public_key="$(dirname "$0")/../../backend/internal/httpserver/update-public-key.pub"
gh release download "$tag" --repo "$repository" --dir "$assets" \
  --pattern release-manifest.json --pattern release-manifest.json.sig
base64 --decode "$manifest.sig" > "$assets/signature"
openssl pkeyutl -verify -pubin -inkey "$public_key" -rawin \
  -in "$manifest" -sigfile "$assets/signature"
jq -e --arg version "$version" '.version == $version and (.componentManifest | type == "object")' "$manifest" >/dev/null

release_dir="$install_dir/releases/$version"
sudo -n install -d -m 0755 "$release_dir"
sudo -n install -m 0644 "$manifest" "$release_dir/release-manifest.json"
sudo -n "$install_dir/deploy-blue-green.sh" "$version"

curl -kfSs --max-time 15 "https://$host:12443/readyz" | jq -e '.status == "ok"'
sudo -n jq -e --arg version "$version" '.version == $version' "$install_dir/current-release.json"
printf '159 is ready on %s\n' "$version"
