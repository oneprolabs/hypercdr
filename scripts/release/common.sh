#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/../.." && pwd)"
WORKSPACE_DIR="$(cd "${ROOT_DIR}/.." && pwd)"
RUNTIME_ROOT="${HCDR_RUNTIME_ROOT:-${WORKSPACE_DIR}/hypercdr-runtime}"

DEFAULT_HOST="192.168.8.149"
DEFAULT_GO="/usr/local/go/bin/go"
DEFAULT_GOPROXY="https://goproxy.cn,direct"
DEFAULT_NPM_REGISTRY="https://registry.npmmirror.com"
DEFAULT_BUILD_ROOT="${RUNTIME_ROOT}/build/platform"
DEFAULT_CACHE_ROOT="${RUNTIME_ROOT}/cache"

resolve_velero_image_tag() {
  if [[ -n "${HCDR_VELERO_IMAGE_TAG:-}" ]]; then
    printf '%s\n' "$HCDR_VELERO_IMAGE_TAG"
    return
  fi
  source "${ROOT_DIR}/scripts/release/dependency-fingerprint.sh"
  default_velero_image_tag
}

die() {
  echo "error: $*" >&2
  exit 1
}

log() {
  echo "==> $*"
}

docker_push_with_retry() {
  local image="$1" attempt=1 max_attempts="${HCDR_DOCKER_PUSH_ATTEMPTS:-5}"
  while ! docker push "${image}"; do
    if (( attempt >= max_attempts )); then
      echo "error: failed to push ${image} after ${max_attempts} attempts" >&2
      return 1
    fi
    local delay=$((5 * attempt))
    log "Push failed for ${image}; retrying in ${delay}s (${attempt}/${max_attempts})"
    sleep "${delay}"
    ((attempt++))
  done
}

docker_build_with_retry() {
  local image="$1"; shift
  local attempt=1 max_attempts="${HCDR_DOCKER_BUILD_ATTEMPTS:-3}"
  while ! docker build -t "${image}" "$@"; do
    if (( attempt >= max_attempts )); then
      echo "error: failed to build ${image} after ${max_attempts} attempts" >&2
      return 1
    fi
    local delay=$((10 * attempt))
    log "Build failed for ${image}; retrying in ${delay}s (${attempt}/${max_attempts})"
    sleep "${delay}"
    ((attempt++))
  done
}

docker_pull_with_retry() {
  local image="$1" attempt=1 max_attempts="${HCDR_DOCKER_PUSH_ATTEMPTS:-5}"
  while ! docker pull --platform linux/amd64 "${image}"; do
    if (( attempt >= max_attempts )); then return 1; fi
    local delay=$((5 * attempt)); log "Pull verification failed for ${image}; retrying in ${delay}s (${attempt}/${max_attempts})"; sleep "${delay}"; ((attempt++))
  done
}

docker_manifest_inspect_with_retry() {
  local image="$1" attempt=1 max_attempts="${HCDR_DOCKER_PUSH_ATTEMPTS:-5}"
  while ! docker manifest inspect "${image}" >/dev/null 2>&1; do
    if (( attempt >= max_attempts )); then return 1; fi
    local delay=$((5 * attempt)); log "Manifest verification failed for ${image}; retrying in ${delay}s (${attempt}/${max_attempts})"; sleep "${delay}"; ((attempt++))
  done
}

docker_manifest_verify_or_warn() {
  local image="$1"
  if ! docker_manifest_inspect_with_retry "$image"; then
    echo "warning: registry manifest verification unavailable for ${image}; push digest was already obtained" >&2
  fi
}

docker_manifest_digest() {
  local reference="$1" response status
  if response="$(timeout --kill-after=10 "${HCDR_DOCKER_OPERATION_TIMEOUT_SECONDS:-60}" \
    docker manifest inspect --verbose "$reference" 2>&1)"; then
    printf '%s' "$response" | jq -er '
      (if type == "array" then
        map(select(.Descriptor.platform.os == "linux" and .Descriptor.platform.architecture == "amd64"))[0].Descriptor.digest
      else .Descriptor.digest end) | select(test("^sha256:[0-9a-f]{64}$"))' || return 2
  else
    status=$?
    if [[ "$response" == *"unsupported manifest format"* ]]; then
      local manifest digest
      manifest="$(mktemp)" || return 2
      # Buildx can return the exact bytes of a single-image Docker v2 manifest.
      if timeout --kill-after=10 "${HCDR_DOCKER_OPERATION_TIMEOUT_SECONDS:-60}" \
        docker buildx imagetools inspect --raw "$reference" >"$manifest" &&
        jq -e '.schemaVersion == 2 and
          (.mediaType == "application/vnd.docker.distribution.manifest.v2+json" or
           .mediaType == "application/vnd.oci.image.manifest.v1+json") and
          (.config.digest | type == "string") and (.layers | type == "array")' "$manifest" >/dev/null &&
        digest="$(sha256sum <"$manifest")"; then
        rm -f "$manifest"
        printf 'sha256:%s\n' "${digest%% *}"
        return 0
      fi
      rm -f "$manifest"
    fi
    if [[ "$status" != 124 && "$status" != 137 ]] &&
      { [[ "$response" == *"$reference: not found"* ]] ||
        printf '%s' "$response" | grep -Eiq 'manifest unknown|no such manifest'; }; then
      return 1
    fi
    printf 'Dependency registry lookup failed for %s (status %s): %s\n' "$reference" "$status" "$response" >&2
    return 2
  fi
}

dependency_target_matches() {
  local source="$1" target="$2" source_digest target_digest
  source_digest="$(docker_manifest_digest "$source")" || return 1
  target_digest="$(docker_manifest_digest "$target")" || return 1
  [[ "$source_digest" =~ ^sha256:[0-9a-f]{64}$ && "$source_digest" == "$target_digest" ]]
}

dependency_target_matches_digest() {
  local target="$1" expected="$2" actual status
  if actual="$(docker_manifest_digest "$target")"; then
    if [[ "$actual" == "$expected" && "$expected" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      return 0
    fi
    printf 'Dependency digest mismatch for %s: expected %s, received %s\n' "$target" "$expected" "$actual" >&2
    return 2
  else
    status=$?
    return "$status"
  fi
}

require_version() {
  local version="${1:-}"
  [[ -n "${version}" ]] || die "version is required, for example ce-v0.0.0"
  [[ "${version}" =~ ^ce-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ || "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]{8}$ || "${version}" =~ ^v[0-9]{8}\.[0-9]+$ ]] || die "version must match ce-vMAJOR.MINOR.PATCH (or a historical release), got ${version}"
}

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "$1 is required"
}

require_registry() {
  local registry="${1:-}"
  [[ -n "${registry}" ]] || die "registry is required, pass --registry HOST:PORT/hypercdr or set HCDR_IMAGE_REGISTRY"
}

go_bin() {
  local go="${HCDR_GO_BIN:-${DEFAULT_GO}}"
  if [[ "${go}" != */* ]]; then
    go="$(command -v "${go}" || true)"
  fi
  [[ -n "${go}" && -x "${go}" ]] || die "Go binary not found or not executable: ${HCDR_GO_BIN:-${DEFAULT_GO}}"
  # Respect the toolchain selected by go.mod/go.work. The system go command may
  # be a bootstrap toolchain (for example 1.24) while `go env GOROOT` points at
  # an already installed, module-qualified toolchain (for example 1.25.13).
  # Build commands intentionally use GOTOOLCHAIN=local after this resolution so
  # a formal release never downloads a compiler halfway through a build.
  local selected_goroot selected_go
  selected_goroot="$("${go}" env GOROOT 2>/dev/null || true)"
  selected_go="${selected_goroot}/bin/go"
  if [[ -n "${selected_goroot}" && -x "${selected_go}" ]]; then
    go="${selected_go}"
  fi
  echo "${go}"
}

source "${ROOT_DIR}/scripts/lib/registry-config.sh"

release_work_dir() {
  local version="$1"
  echo "${HCDR_BUILD_ROOT:-${DEFAULT_BUILD_ROOT}}/${version}"
}
