installation_resource() {
  kubectl -n "$NAMESPACE" get "$1" "$2" --ignore-not-found --request-timeout=15s -o "jsonpath=$3"
}

check_installation_credential() {
  local credential
  credential="$(installation_resource secret hypercdr-agent-credential '{.metadata.uid}')" || fail "Cannot inspect Agent registration credentials; no cleanup was performed."
  [[ -z "$credential" ]] || fail "This cluster is already registered. Do not register it again. To unregister it, use the cluster page on the control platform. No resources were changed."
}

# A namespace can be deleted only after every object has been recognized. The
# list is deliberately restricted to installer resources and their controllers'
# children; an unrelated object or an unavailable API stops cleanup.
installation_residue_object_allowed() {
  local resource="$1" name="$2" owner="$3" parent="$4"
  case "$resource/$name" in
    deployments.apps/hypercdr-comm-agent|deployments.apps/velero|daemonsets.apps/node-agent)
      [[ "$owner" == hypercdr ]] ;;
    controllerrevisions.apps/node-agent-*) [[ "$parent" == DaemonSet:node-agent:* ]] ;;
    replicasets.apps/hypercdr-comm-agent-*|replicasets.apps/velero-*)
      [[ "$parent" == Deployment:hypercdr-comm-agent:* || "$parent" == Deployment:velero:* ]] ;;
    pods/hypercdr-comm-agent-*|pods/velero-*|pods/node-agent-*)
      [[ "$parent" == ReplicaSet:hypercdr-comm-agent-* || "$parent" == ReplicaSet:velero-* || "$parent" == DaemonSet:node-agent:* ]] ;;
    configmaps/hypercdr-install-state|configmaps/hypercdr-agent-uninstaller|configmaps/hypercdr-platform-ca|configmaps/node-agent-config|configmaps/backup-repository-config|configmaps/kube-root-ca.crt|configmaps/openshift-service-ca.crt|configmaps/hypercdr-volume-policy-v1-*) return 0 ;;
    secrets/hypercdr-agent-bootstrap|secrets/velero-repo-credentials|secrets/"${IMAGE_PULL_SECRET:-hypercdr-registry}") return 0 ;;
    secrets/velero-token-*|secrets/velero-dockercfg-*|secrets/hypercdr-agent-token-*|secrets/hypercdr-agent-dockercfg-*|secrets/default-token-*|secrets/default-dockercfg-*|secrets/builder-token-*|secrets/builder-dockercfg-*|secrets/deployer-token-*|secrets/deployer-dockercfg-*) return 0 ;;
    persistentvolumeclaims/hypercdr-agent-state) [[ "$owner" == hypercdr ]] ;;
    serviceaccounts/default|serviceaccounts/hypercdr-agent|serviceaccounts/velero|serviceaccounts/builder|serviceaccounts/deployer|roles.rbac.authorization.k8s.io/hypercdr-cache-clean|rolebindings.rbac.authorization.k8s.io/hypercdr-cache-clean|rolebindings.rbac.authorization.k8s.io/system:deployers|rolebindings.rbac.authorization.k8s.io/system:image-builders|rolebindings.rbac.authorization.k8s.io/system:image-pullers|events/*|events.events.k8s.io/*) return 0 ;;
    *) return 1 ;;
  esac
}

inspect_installation_residue() {
  check_installation_credential
  local marker deployment bootstrap recognized=false resources resource objects name owner parent
  marker="$(installation_resource configmap hypercdr-install-state '{.metadata.labels.app\.kubernetes\.io/managed-by}')" || fail "Cannot inspect installation ownership; no cleanup was performed."
  deployment="$(installation_resource deployment hypercdr-comm-agent '{.metadata.labels.app\.kubernetes\.io/managed-by}')" || fail "Cannot inspect Agent ownership; no cleanup was performed."
  bootstrap="$(installation_resource secret hypercdr-agent-bootstrap '{.metadata.labels.app\.kubernetes\.io/managed-by}')" || fail "Cannot inspect bootstrap ownership; no cleanup was performed."
  for owner in "$marker" "$deployment" "$bootstrap"; do
    [[ -z "$owner" || "$owner" == hypercdr ]] || fail "Installation resource ownership is uncertain; nothing was deleted."
    [[ "$owner" != hypercdr ]] || recognized=true
  done
  [[ "$recognized" == true ]] || fail "Cannot verify that these remnants belong to HyperCDR; nothing was deleted."
  resources="$(kubectl api-resources --verbs=list --namespaced --request-timeout=15s -o name)" || fail "Cannot discover namespace resources; nothing was deleted."
  for resource in $resources; do
    # Metrics are read-only API projections, not stored namespace objects.
    [[ "$resource" != *.metrics.k8s.io && "$resource" != *.custom.metrics.k8s.io ]] || continue
    objects="$(kubectl -n "$NAMESPACE" get "$resource" --ignore-not-found --request-timeout=15s -o 'jsonpath={range .items[*]}{.metadata.name}{"|"}{.metadata.labels.app\.kubernetes\.io/managed-by}{"|"}{range .metadata.ownerReferences[*]}{.kind}{":"}{.name}{":"}{.uid}{end}{"\n"}{end}')" || fail "Cannot inspect $resource in $NAMESPACE; cleanup stopped."
    while IFS='|' read -r name owner parent; do
      [[ -n "$name" ]] || continue
      installation_residue_object_allowed "$resource" "$name" "$owner" "$parent" || fail "Resource $resource/$name is not an installation remnant. It was not deleted; review the unrelated or existing backup resources before retrying."
    done <<< "$objects"
  done
  inspect_installation_rbac
  RESIDUE_PV="$(installation_resource pvc hypercdr-agent-state '{.spec.volumeName}')" || fail "Cannot inspect Agent state volume."
  if [[ -n "$RESIDUE_PV" ]]; then
    local identity
    identity="$(kubectl get pv "$RESIDUE_PV" --request-timeout=15s -o 'jsonpath={.spec.claimRef.namespace}|{.spec.claimRef.name}|{.spec.persistentVolumeReclaimPolicy}')" || fail "Cannot inspect Agent PV $RESIDUE_PV; cleanup stopped."
    [[ "$identity" == "$NAMESPACE|hypercdr-agent-state|Delete" ]] || fail "Agent PV $RESIDUE_PV has unexpected ownership or does not use Delete reclamation. Nothing was deleted; review this volume manually."
  fi
}

inspect_installation_rbac() {
  local rbac binding references refname role
  references="$(kubectl get clusterrolebindings --request-timeout=15s -o 'jsonpath={range .items[*]}{.metadata.name}{"|"}{.roleRef.name}{"\n"}{end}')" || fail "Cannot inspect shared cluster RBAC; nothing was deleted."
  for rbac in "$AGENT_RBAC_NAME" "$VELERO_RBAC_NAME"; do
    binding="$(kubectl get clusterrolebinding "$rbac" --ignore-not-found --request-timeout=15s -o 'jsonpath={.roleRef.name}|{range .subjects[*]}{.kind}{":"}{.namespace}{":"}{.name}{","}{end}')" || fail "Cannot inspect cluster RBAC $rbac."
    case "$binding" in
      ''|"$rbac|ServiceAccount:$NAMESPACE:hypercdr-agent,"|"$rbac|ServiceAccount:$NAMESPACE:velero,") ;;
      *) fail "Cluster RBAC $rbac has foreign subjects; nothing was deleted." ;;
    esac
    while IFS='|' read -r refname role; do
      [[ "$role" != "$rbac" || "$refname" == "$rbac" ]] || fail "Cluster role $rbac is shared with $refname; nothing was deleted."
    done <<< "$references"
  done
}

confirm_installation_residue_cleanup() {
  local answer
  [[ "$INTERACTIVE" == true ]] || fail "Incomplete HyperCDR installation detected. Cleanup requires interactive confirmation; no resources were deleted."
  if ! { exec 3<>/dev/tty; } 2>/dev/null; then
    fail "Incomplete HyperCDR installation detected. No interactive terminal is available; no resources were deleted."
  fi
  printf '\nClean up the previous HyperCDR installation, including its Agent state volume, and register again? [y/N]: ' >&3
  if ! IFS= read -r answer <&3; then
    exec 3>&-
    fail "Cleanup canceled; no resources were deleted."
  fi
  exec 3>&-
  [[ "$answer" == y || "$answer" == Y ]] || fail "Cleanup declined; installation stopped without deleting resources."
}

# Bind deletes to the object we inspected, rather than a name that could have
# been replaced while the user was reading the confirmation prompt.
delete_installation_residue() {
  local resource="$1" name="$2" path="$3" snapshot uid version
  snapshot="$(kubectl get "$resource" "$name" --ignore-not-found --request-timeout=15s -o 'jsonpath={.metadata.uid}|{.metadata.resourceVersion}')" || fail "Cannot inspect cleanup resource $resource/$name."
  IFS='|' read -r uid version <<< "$snapshot"
  [[ -n "$uid" ]] || return 0
  [[ -n "$version" ]] || fail "Missing resource version for $resource/$name; cleanup stopped."
  printf '{"apiVersion":"v1","kind":"DeleteOptions","propagationPolicy":"Foreground","preconditions":{"uid":"%s","resourceVersion":"%s"}}' "$uid" "$version" |
    kubectl delete --raw "$path" -f - --request-timeout=15s >/dev/null || fail "Resource $resource/$name changed or could not be deleted; cleanup stopped."
}

cleanup_installation_residue() {
  inspect_installation_residue
  log_warn "No registration credential exists. The previous HyperCDR installation in $NAMESPACE will be removed, including Agent/Velero workloads, configuration and the Agent state PVC/PV ${RESIDUE_PV:-'(unbound)'}."
  log_warn "Application namespaces, shared CRDs, StorageClasses, storage drivers and external backups are retained."
  confirm_installation_residue_cleanup
  inspect_installation_residue
  # Stop registration attempts before the final credential check. Never delete
  # a credential that appeared while confirmation or shutdown was in progress.
  kubectl -n "$NAMESPACE" delete deployment hypercdr-comm-agent --ignore-not-found --wait=true --timeout=120s || fail "Cannot stop the previous Agent; cleanup stopped."
  check_installation_credential
  inspect_installation_residue
  local pv="$RESIDUE_PV"
  delete_installation_residue namespace "$NAMESPACE" "/api/v1/namespaces/$NAMESPACE"
  kubectl wait --for=delete "namespace/$NAMESPACE" --timeout=180s || fail "Namespace $NAMESPACE is still deleting. Resolve the reported finalizers and rerun installation; no new installation was started."
  if [[ -n "$pv" ]]; then
    kubectl wait --for=delete "pv/$pv" --timeout=180s || fail "Agent PV $pv is still deleting. Wait for the storage driver to finish before retrying; no new installation was started."
  fi
  # RBAC is namespace-specific, but a role may have been reused by a foreign
  # binding. Preserve shared roles and never delete foreign bindings.
  local rbac bindings binding
  for rbac in "$AGENT_RBAC_NAME" "$VELERO_RBAC_NAME"; do
    binding="$(kubectl get clusterrolebinding "$rbac" --ignore-not-found --request-timeout=15s -o 'jsonpath={.roleRef.name}|{range .subjects[*]}{.kind}{":"}{.namespace}{":"}{.name}{","}{end}')" || fail "Cannot inspect cluster RBAC $rbac."
    case "$binding" in
      '' ) ;;
      "$rbac|ServiceAccount:$NAMESPACE:hypercdr-agent,"|"$rbac|ServiceAccount:$NAMESPACE:velero,")
        delete_installation_residue clusterrolebinding "$rbac" "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings/$rbac" ;;
      *) fail "Cluster RBAC $rbac belongs to other resources; it was retained. Review it before reinstalling." ;;
    esac
    bindings="$(kubectl get clusterrolebindings --request-timeout=15s -o 'jsonpath={range .items[*]}{.roleRef.name}{"\n"}{end}')" || fail "Cannot check shared cluster roles."
    if ! grep -Fxq "$rbac" <<< "$bindings"; then
      delete_installation_residue clusterrole "$rbac" "/apis/rbac.authorization.k8s.io/v1/clusterroles/$rbac"
    fi
  done
  RESIDUAL_INSTALLATION_CLEANED=true
  NAMESPACE_EXISTS=false
  AGENT_DEPLOYMENT_EXISTS=false
  log_ok "Previous HyperCDR installation and Agent state volume removed; starting a clean registration."
}

check_existing_agent_installation() {
  local existing_agents residue
  RESIDUAL_INSTALLATION_CLEANED=false
  # Credentials take priority over all workload and installation-state checks.
  check_installation_credential
  local registered_namespaces
  registered_namespaces="$(kubectl get secrets -A --field-selector metadata.name=hypercdr-agent-credential --request-timeout=15s -o 'jsonpath={range .items[*]}{.metadata.namespace}{"\n"}{end}')" || fail "Cannot inspect existing cluster registration credentials; no resources were changed."
  [[ -z "$registered_namespaces" ]] || fail "This cluster is already registered (namespace: $registered_namespaces). Do not register it again. To unregister it, use the cluster page on the control platform. No resources were changed."
  existing_agents="$(kubectl get deployments -A --request-timeout=15s -o jsonpath='{range .items[?(@.metadata.name=="hypercdr-comm-agent")]}{.metadata.namespace}{"\n"}{end}')" || fail "Cannot check existing Agent installations; no cleanup was performed."
  if [[ -n "$existing_agents" && "$existing_agents" != "$NAMESPACE" ]]; then
    fail "A HyperCDR Agent exists in another namespace. Check that installation and unregister it on its control platform before registering again. No resources were changed."
  fi
  residue="$(kubectl -n "$NAMESPACE" get deployment/hypercdr-comm-agent deployment/velero daemonset/node-agent configmap/hypercdr-install-state configmap/hypercdr-agent-uninstaller secret/hypercdr-agent-bootstrap pvc/hypercdr-agent-state --ignore-not-found --request-timeout=15s -o name)" || fail "Cannot inspect installation remnants; no cleanup was performed."
  if [[ -n "$residue" ]]; then
    cleanup_installation_residue
  else
    log_ok "No existing HyperCDR Agent installation was found"
  fi
}
