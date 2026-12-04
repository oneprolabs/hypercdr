installation_resource() {
  kubectl -n "$NAMESPACE" get "$1" "$2" --ignore-not-found -o "jsonpath=$3"
}

inspect_installation_residue() {
  local credential marker deployment bootstrap pvc
  credential="$(installation_resource secret hypercdr-agent-credential '{.metadata.uid}')" || fail "Cannot inspect existing Agent credentials; no cleanup was performed."
  [[ -z "$credential" ]] || fail "An Agent registration credential already exists. Use the normal uninstall or migration workflow; automatic cleanup is refused."
  marker="$(installation_resource configmap hypercdr-install-state '{.metadata.labels.app\.kubernetes\.io/managed-by}|{.data.state}')" || fail "Cannot inspect installation state; no cleanup was performed."
  [[ "$marker" == 'hypercdr|installing' ]] || fail "Existing resources may belong to a valid or older installation. Their incomplete-installation ownership cannot be verified; no cleanup was performed."
  deployment="$(installation_resource deployment hypercdr-comm-agent '{.metadata.labels.app\.kubernetes\.io/managed-by}|{.status.readyReplicas}|{.spec.template.spec.serviceAccountName}')" || fail "Cannot inspect the Agent deployment; no cleanup was performed."
  [[ -z "$deployment" || "$deployment" == 'hypercdr||hypercdr-agent' || "$deployment" == 'hypercdr|0|hypercdr-agent' ]] || fail "The Agent is ready or its ownership is uncertain; automatic cleanup is refused."
  bootstrap="$(installation_resource secret hypercdr-agent-bootstrap '{.metadata.labels.app\.kubernetes\.io/managed-by}|{.metadata.uid}')" || fail "Cannot inspect bootstrap ownership; no cleanup was performed."
  [[ -z "$bootstrap" || "$bootstrap" == hypercdr\|?* ]] || fail "Bootstrap ownership is uncertain; automatic cleanup is refused."
  pvc="$(installation_resource pvc hypercdr-agent-state '{.metadata.labels.app\.kubernetes\.io/managed-by}|{.status.phase}|{.spec.volumeName}')" || fail "Cannot inspect the Agent PVC; no cleanup was performed."
  [[ -z "$pvc" || "$pvc" == 'hypercdr|Pending|' || "$pvc" == 'hypercdr||' ]] || fail "The Agent PVC is bound, contains data, or has uncertain ownership. It will not be deleted automatically; use the normal uninstall workflow."
  local resource backend
  for resource in deployment/velero daemonset/node-agent; do
    backend="$(kubectl -n "$NAMESPACE" get "$resource" --ignore-not-found -o 'jsonpath={.metadata.labels.app\.kubernetes\.io/managed-by}|{.metadata.uid}')" || fail "Cannot verify backup backend ownership; no cleanup was performed."
    [[ -z "$backend" || "$backend" == hypercdr\|?* ]] || fail "Backup backend ownership is uncertain; automatic cleanup and reuse are refused."
  done
}

confirm_installation_residue_cleanup() {
  local answer
  [[ "$INTERACTIVE" == true ]] || fail "Incomplete HyperCDR installation detected. Cleanup requires interactive confirmation; no resources were deleted."
  if ! { exec 3<>/dev/tty; } 2>/dev/null; then
    fail "Incomplete HyperCDR installation detected. No interactive terminal is available; no resources were deleted."
  fi
  printf '\nClean up these incomplete HyperCDR resources and retry installation? [y/N]: ' >&3
  if ! IFS= read -r answer <&3; then
    exec 3>&-
    fail "Cleanup canceled; no resources were deleted."
  fi
  exec 3>&-
  [[ "$answer" == y || "$answer" == Y ]] || fail "Cleanup declined; installation stopped without deleting resources."
}

cleanup_installation_residue() {
  inspect_installation_residue
  log_warn "A previous HyperCDR installation did not finish. Only the following verified installer resources may be removed from ${NAMESPACE}:"
  local resource
  for resource in deployment/hypercdr-comm-agent secret/hypercdr-agent-bootstrap pvc/hypercdr-agent-state; do
    kubectl -n "$NAMESPACE" get "$resource" --ignore-not-found -o name || fail "Cannot list cleanup resources; nothing was deleted."
  done
  log_warn "The namespace, bound volumes, Velero/OADP resources, shared CRDs, StorageClasses and unrelated resources are retained."
  confirm_installation_residue_cleanup
  inspect_installation_residue
  delete_installation_residue deployment hypercdr-comm-agent
  inspect_installation_residue
  delete_installation_residue secret hypercdr-agent-bootstrap
  delete_installation_residue pvc hypercdr-agent-state
  RESIDUAL_INSTALLATION_CLEANED=true
  log_ok "Incomplete Agent resources were removed; continuing in the existing namespace."
}

delete_installation_residue() {
  local snapshot uid version owner phase volume path
  snapshot="$(installation_resource "$1" "$2" '{.metadata.uid}|{.metadata.resourceVersion}|{.metadata.labels.app\.kubernetes\.io/managed-by}|{.status.phase}|{.spec.volumeName}')" || fail "Cannot recheck cleanup resource $1/$2; installation stopped."
  IFS='|' read -r uid version owner phase volume <<< "$snapshot"
  [[ -n "$uid" ]] || return 0
  [[ "$owner" == hypercdr && -n "$version" ]] || fail "Ownership changed for $1/$2; cleanup stopped."
  if [[ "$1" == pvc ]]; then
    [[ -z "$volume" && ( -z "$phase" || "$phase" == Pending ) ]] || fail "The Agent PVC is no longer unbound; cleanup stopped."
  fi
  case "$1" in
    deployment) path="/apis/apps/v1/namespaces/${NAMESPACE}/deployments/$2" ;;
    secret) path="/api/v1/namespaces/${NAMESPACE}/secrets/$2" ;;
    pvc) path="/api/v1/namespaces/${NAMESPACE}/persistentvolumeclaims/$2" ;;
    *) fail "Unsupported cleanup resource; nothing was deleted." ;;
  esac
  printf '{"apiVersion":"v1","kind":"DeleteOptions","propagationPolicy":"Foreground","preconditions":{"uid":"%s","resourceVersion":"%s"}}' "$uid" "$version" |
    kubectl delete --raw "$path" -f - >/dev/null || fail "Resource $1/$2 changed or could not be deleted; cleanup stopped."
  kubectl -n "$NAMESPACE" wait --for=delete "$1/$2" --timeout=120s || fail "Timed out deleting $1/$2; no finalizers were removed."
}

check_existing_agent_installation() {
  local existing_agents marker
  RESIDUAL_INSTALLATION_CLEANED=false
  existing_agents="$(kubectl get deployments -A -o jsonpath='{range .items[?(@.metadata.name=="hypercdr-comm-agent")]}{.metadata.namespace}{"\n"}{end}')" || fail "Cannot check existing Agent installations; no cleanup was performed."
  if [[ -n "$existing_agents" && "$existing_agents" != "$NAMESPACE" ]]; then
    fail "An existing HyperCDR Agent was found in another namespace. Use the normal uninstall or migration workflow; no cleanup was performed."
  fi
  marker="$(installation_resource configmap hypercdr-install-state '{.metadata.uid}')" || fail "Cannot inspect prior installation state; no cleanup was performed."
  if [[ -n "$existing_agents" || -n "$marker" ]]; then
    cleanup_installation_residue
  else
    local residue
    residue="$(kubectl -n "$NAMESPACE" get secret/hypercdr-agent-bootstrap secret/hypercdr-agent-credential pvc/hypercdr-agent-state --ignore-not-found -o name)" || fail "Cannot inspect installation remnants; no cleanup was performed."
    [[ -z "$residue" ]] || fail "Older HyperCDR installation remnants were found, but ownership cannot be verified. No resources were deleted; use the normal uninstall workflow."
    log_ok "No existing HyperCDR Agent installation was found"
  fi
}
