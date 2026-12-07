#!/usr/bin/env bash
set -Eeuo pipefail

INSTALL_DIR="${HCDR_INSTALL_DIR:-/var/lib/hypercdr}"
ENV_FILE="${INSTALL_DIR}/.env"
API_URL="${HCDR_UPGRADE_RUNNER_URL:-https://127.0.0.1:12443}"
[[ -r "$ENV_FILE" ]] || { echo "missing ${ENV_FILE}" >&2; exit 1; }
set -a; # shellcheck disable=SC1090
source "$ENV_FILE"; set +a
TOKEN="${HCDR_RELEASE_TOKEN:-}"
[[ -n "$TOKEN" ]] || { echo "HCDR_RELEASE_TOKEN is required" >&2; exit 1; }
command -v jq >/dev/null || { echo "jq is required" >&2; exit 1; }

api() { curl -ksSf --connect-timeout 5 --max-time 30 -H "X-HyperCDR-Release-Token: ${TOKEN}" "$@"; }
update_job() {
  local id="$1" status="$2" step="$3" progress="$4" message="${5:-}"
  curl -ksSf --connect-timeout 5 --max-time 30 -X POST \
    -H "X-HyperCDR-Release-Token: ${TOKEN}" -H 'Content-Type: application/json' \
    --data "$(jq -nc --arg s "$status" --arg t "$step" --arg m "$message" --argjson p "$progress" --arg e "$(hostname):$$" --argjson started "$([[ "$status" == running ]] && echo true || echo false)" --argjson done "$([[ "$status" == succeeded || "$status" == failed ]] && echo true || echo false)" '{status:$s,step:$t,progress:$p,errorMessage:$m,executorId:$e,markStarted:$started,markDone:$done}')" \
    "${API_URL}/api/v1/platform/upgrades/${id}/status" >/dev/null
}

run_once() {
  local job version id release manifest_file
  job="$(api "${API_URL}/api/v1/platform/upgrades" | jq -c '[.items[] | select(.status == "queued")] | .[0] // empty')" || return 1
  [[ -n "$job" ]] || return 0
  id="$(jq -r .id <<<"$job")"; version="$(jq -r .targetVersion <<<"$job")"
  [[ "$version" =~ ^ce-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ || "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]{8}$ ]] || return 1
  release="$(api "${API_URL}/api/v1/platform/releases/$(jq -r .releaseId <<<"$job")")" || return 1
  jq -e --arg version "$version" '(.version == $version) and (.componentManifest | type == "object" and length > 0)' <<<"$release" >/dev/null || return 1
  update_job "$id" running preparing 5 || return 1
  mkdir -p "${INSTALL_DIR}/releases/${version}" || return 1
  manifest_file="${INSTALL_DIR}/releases/${version}/release-manifest.json"
  if ! jq -n --arg version "$version" --arg schema "$(jq -r '.databaseSchemaVersion // ""' <<<"$release")" \
      --arg apiImage "$(jq -r .apiImage <<<"$release")" --arg apiDigest "$(jq -r .apiImageDigest <<<"$release")" \
      --arg frontendImage "$(jq -r .frontendImage <<<"$release")" --arg frontendDigest "$(jq -r .frontendImageDigest <<<"$release")" \
      --argjson components "$(jq -c '.componentManifest // {}' <<<"$release")" \
      '{version:$version,databaseSchemaVersion:$schema,apiImage:$apiImage,apiImageDigest:$apiDigest,frontendImage:$frontendImage,frontendImageDigest:$frontendDigest,componentManifest:$components}' > "${manifest_file}.tmp"; then
    update_job "$id" failed failed 100 "upgrade manifest is invalid"
    return 1
  fi
  mv "${manifest_file}.tmp" "$manifest_file" || return 1
  chmod 0644 "$manifest_file" || return 1
  if HCDR_UPGRADE_JOB_ID="$id" HCDR_UPGRADE_RUNNER_URL="$API_URL" HCDR_INSTALL_DIR="$INSTALL_DIR" HCDR_COMPOSE_FILE="${INSTALL_DIR}/docker-compose.yaml" "${INSTALL_DIR}/deploy-blue-green.sh" "$version"; then
    update_job "$id" succeeded completed 100
  else
    update_job "$id" failed failed 100 "blue-green deployment failed"
    return 1
  fi
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  # Hold the lock for the process lifetime, including its deployment child.
  # A second runner must not select the same queued job before status changes.
  command -v flock >/dev/null || { echo "flock is required" >&2; exit 1; }
  exec 9>"${INSTALL_DIR}/.upgrade-runner.lock"
  flock -n 9 || { echo "another upgrade runner is active" >&2; exit 1; }
  while true; do
    run_once || true
    sleep "${HCDR_UPGRADE_RUNNER_INTERVAL:-15}"
  done
fi
