package httpserver

// A streamed Bash installer has no reusable script file. Stage the rendered
// body so the Linux timeout supervisor can run it with the original arguments.
const installTimeoutWrapper = `#!/usr/bin/env bash
set -euo pipefail

timeout_minutes=""
args=("$@")
for (( index=0; index<${#args[@]}; index+=2 )); do
  if [[ "${args[index]}" == --timeout-minutes ]]; then
    timeout_minutes="${args[index+1]:-}"
    if ! [[ "$timeout_minutes" =~ ^[1-9][0-9]{0,8}$ ]]; then
      echo "Error: --timeout-minutes requires a positive integer." >&2
      exit 2
    fi
  fi
done

command -v timeout >/dev/null || { echo "Error: Linux timeout is required." >&2; exit 1; }
installer="$(mktemp)"
trap 'rm -f "$installer"' EXIT
cat >"$installer" <<'HCDR_INSTALLER_BODY'
`

const installTimeoutWrapperEnd = `HCDR_INSTALLER_BODY
# An explicit limit supervises the entire install. By default the worker
# enforces its individual request and readiness inactivity limits.
if [[ -z "$timeout_minutes" ]]; then
  unset HCDR_INSTALL_DEADLINE HCDR_INSTALL_TIMEOUT_SECONDS
  bash "$installer" "$@"
  exit $?
fi
export HCDR_INSTALL_TIMEOUT_SECONDS=$((timeout_minutes * 60))
export HCDR_INSTALL_DEADLINE=$(($(date +%s) + HCDR_INSTALL_TIMEOUT_SECONDS))
status=0
# Bounded child commands return at the deadline. Leave the EXIT trap time
# to begin before the supervisor signals the worker as a fallback.
timeout --foreground --kill-after=40s "$((HCDR_INSTALL_TIMEOUT_SECONDS + 3))s" bash "$installer" "$@" || status=$?
if [[ "$status" == 124 ]]; then
  echo "HyperCDR installation timed out after $timeout_minutes minute(s)." >&2
fi
exit "$status"
`
