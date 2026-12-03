# Huawei Cloud CCE provider. No function in this module is called by the Native
# provider; cloud-specific validation remains behind the provider contract.
IMAGE_PULL_PREFLIGHT_STRATEGY="sequential"
provider_huaweicloud_cce_install_backup_backend() { :; }
provider_huaweicloud_cce_rollback_backup_backend() { :; }

provider_huaweicloud_cce_prepare_dependencies() {
  [[ "$(uname -s)" == "Linux" ]] || fail "CCE command-based registration phase one requires a Linux execution host."
  [[ -r /etc/os-release ]] || fail "Unable to identify this Linux distribution from /etc/os-release."
  # shellcheck disable=SC1091
  . /etc/os-release
  case "${ID:-}" in
    ubuntu|debian|rhel|centos|rocky|almalinux) ;;
    *) fail "Unsupported Linux distribution '${ID:-unknown}'. Supported: Ubuntu, Debian, RHEL, CentOS, Rocky Linux, and AlmaLinux." ;;
  esac
  KUBECTL_BIN="$(type -P kubectl)" || fail "kubectl is required but was not found in PATH. Use a Linux administration host with working CCE kubectl access. HyperCDR does not install or replace kubectl."
  log_info "Using existing kubectl: ${KUBECTL_BIN}; no client will be downloaded or replaced"
}

provider_huaweicloud_cce_align_kubectl_version() {
  local server_output server_version server_major server_minor_number client_version client_major client_minor difference
  if ! server_output="$(kubectl --request-timeout=15s get --raw=/version 2>&1)"; then
    fail "Cannot read the CCE server version using existing kubectl ${KUBECTL_BIN} (context ${KUBECTL_CONTEXT:-current}). Check credentials and API connectivity. kubectl error: ${server_output}"
  fi
  server_version="$(grep -o '"gitVersion"[[:space:]]*:[[:space:]]*"v[0-9][^"]*"' <<<"$server_output" | head -n1 | cut -d'"' -f4 || true)"
  [[ "$server_version" =~ ^v([0-9]+)\.([0-9]+)\. ]] || fail "Unable to determine the CCE Kubernetes server version."
  server_major="${BASH_REMATCH[1]}"; server_minor_number="${BASH_REMATCH[2]}"
  [[ "$server_major" == "1" && "$server_minor_number" -ge 27 && "$server_minor_number" -le 36 ]] || fail "CCE Kubernetes ${server_version} is outside the allowed registration range v1.27-v1.36."
  if [[ "$server_minor_number" == "36" ]]; then
    log_info "CCE Kubernetes v1.36 registration is enabled for compatibility testing; validate CSI backup and restore before production use."
  fi
  client_version="$(kubectl version --client -o json 2>/dev/null | grep -o '"gitVersion"[[:space:]]*:[[:space:]]*"v[0-9][^"]*"' | head -n1 | cut -d'"' -f4 || true)"
  if [[ "$client_version" =~ ^v([0-9]+)\.([0-9]+)\. ]]; then
    client_major="${BASH_REMATCH[1]}"; client_minor="${BASH_REMATCH[2]}"
    difference=$((10#$client_minor - 10#$server_minor_number))
    if [[ "$client_major" != "$server_major" || "$difference" -lt -1 || "$difference" -gt 1 ]]; then
      log_warn "Existing kubectl ${client_version} and CCE ${server_version} exceed the upstream recommended version skew. Continuing with this client; installation depends on actual API and permission checks, not version equality."
    fi
  else
    log_warn "Could not determine the existing kubectl client version. Continuing with actual API and permission checks; the client will not be changed."
  fi
  log_ok "CCE ${server_version} is reachable with existing kubectl ${client_version:-unknown}; retaining ${KUBECTL_BIN}"
}

provider_huaweicloud_cce_select_context() { select_registration_kubeconfig; }

provider_huaweicloud_cce_verify() {
  log_info "Verifying Huawei Cloud CCE compatibility"
  local provider_ids cce_markers system_components unsupported_nodes permission verb resource
  if ! provider_ids="$(kubectl --request-timeout=15s get nodes -o jsonpath='{range .items[*]}{.spec.providerID}{"\n"}{end}' 2>&1)"; then
    fail "CCE identity check could not query node provider IDs using ${KUBECTL_BIN}. Check credentials, node-list permission, and API connectivity. kubectl error: ${provider_ids}"
  fi
  if ! cce_markers="$(kubectl --request-timeout=15s get nodes --show-labels 2>&1)"; then
    fail "CCE identity check could not query node labels using ${KUBECTL_BIN}. Check credentials, node-list permission, and API connectivity. kubectl error: ${cce_markers}"
  fi
  if ! grep -Eqi 'huaweicloud|cce' <<<"${provider_ids} ${cce_markers}"; then
    if ! system_components="$(kubectl --request-timeout=15s -n kube-system get deployments,daemonsets 2>&1)"; then
      fail "CCE identity check could not query kube-system components using ${KUBECTL_BIN}. Check credentials, workload-list permission, and API connectivity. kubectl error: ${system_components}"
    fi
    cce_markers+=" ${system_components}"
  fi
  grep -Eqi 'huaweicloud|cce' <<<"${provider_ids} ${cce_markers}" || fail "The selected cluster could not be verified as Huawei Cloud CCE. Check the kubeconfig and target context."
  unsupported_nodes="$(kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.nodeInfo.operatingSystem}{" "}{.status.nodeInfo.architecture}{"\n"}{end}' | awk '$2 != "linux" || ($3 != "amd64" && $3 != "x86_64" && $3 != "arm64" && $3 != "aarch64")')"
  [[ -z "$unsupported_nodes" ]] || fail "CCE registration supports Linux amd64 or arm64 workers. Unsupported nodes: ${unsupported_nodes//$'\n'/, }"
  for permission in 'create namespaces' 'create clusterroles.rbac.authorization.k8s.io' 'create clusterrolebindings.rbac.authorization.k8s.io' 'create deployments.apps' 'create daemonsets.apps' 'create secrets' 'create persistentvolumeclaims'; do
    verb="${permission%% *}"; resource="${permission#* }"
    kubectl auth can-i "$verb" "$resource" --all-namespaces | grep -qx yes || fail "CCE kubeconfig lacks required permission: ${verb} ${resource}"
  done
  # CCE kubeconfigs commonly expose the generic context "internal". The
  # provider-owned ConfigMap contains the user-visible cluster name and is
  # authoritative when available.
  DETECTED_CLUSTER_NAME="$(kubectl -n kube-system get configmap cluster-config -o jsonpath='{.data.alias}' 2>/dev/null || true)"
  [[ -n "$DETECTED_CLUSTER_NAME" ]] || DETECTED_CLUSTER_NAME="${KUBECTL_CONTEXT:-$(kubectl config current-context 2>/dev/null || true)}"
  DETECTED_CLOUD_REGION="$(kubectl get nodes -o jsonpath='{.items[0].metadata.labels.topology\.kubernetes\.io/region}' 2>/dev/null || true)"
  DETECTED_CLOUD_CLUSTER_ID="$(kubectl get namespace kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
  [[ -n "$DETECTED_CLOUD_CLUSTER_ID" ]] || fail "Unable to read the stable CCE cluster identity from namespace/kube-system."
  if [[ -z "$DETECTED_CLUSTER_NAME" || "$DETECTED_CLUSTER_NAME" == "kubernetes-admin@kubernetes" || "$DETECTED_CLUSTER_NAME" == "kubernetes" ]]; then
    DETECTED_CLUSTER_NAME="cce-${DETECTED_CLOUD_CLUSTER_ID:0:8}"
  fi
  log_ok "Huawei Cloud CCE cluster verified: ${DETECTED_CLUSTER_NAME:-unknown}"
}

provider_huaweicloud_cce_prepare_platform_trust() {
  platform_ca_file="$(mktemp)"
  curl -k -fsSL "$PLATFORM_CA_URL" -o "$platform_ca_file" && grep -q 'BEGIN CERTIFICATE' "$platform_ca_file" || fail "Platform TLS certificate could not be downloaded or is invalid. No Agent resources were installed with insecure TLS."
  PLATFORM_TLS_SKIP_VERIFY="false"
}

provider_huaweicloud_cce_prepare_preflight() {
  kubectl -n "$PREFLIGHT_NAMESPACE" create configmap hypercdr-platform-ca --from-file=ca.crt="$platform_ca_file" --dry-run=client -o yaml | kubectl_apply_retry
}

provider_huaweicloud_cce_dynamic_pvc_preflight() {
  log_info "Checking dynamic PVC provisioning with StorageClass ${STORAGE_CLASS}"
  cat <<YAML | kubectl_apply_retry >/dev/null
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: hypercdr-storage-preflight
  namespace: ${PREFLIGHT_NAMESPACE}
spec:
  accessModes: ["ReadWriteOnce"]
  storageClassName: ${STORAGE_CLASS}
  resources:
    requests:
      storage: 1Gi
---
apiVersion: v1
kind: Pod
metadata:
  name: hypercdr-storage-preflight
  namespace: ${PREFLIGHT_NAMESPACE}
spec:
  serviceAccountName: default
  automountServiceAccountToken: false
  restartPolicy: Never
${IMAGE_PULL_SECRETS_BLOCK}
  containers:
    - name: storage-check
      image: ${VELERO_IMAGE}
      imagePullPolicy: IfNotPresent
      command: ["/velero", "version", "--client-only"]
      volumeMounts:
        - {name: data, mountPath: /preflight}
  volumes:
    - name: data
      persistentVolumeClaim: {claimName: hypercdr-storage-preflight}
YAML
  local deadline=$((SECONDS + 120)) phase
  while [[ $SECONDS -lt $deadline ]]; do
    phase="$(kubectl -n "$PREFLIGHT_NAMESPACE" get pvc hypercdr-storage-preflight -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    if [[ "$phase" == "Bound" ]]; then
      log_ok "Dynamic PVC provisioning passed with StorageClass ${STORAGE_CLASS}"
      return 0
    fi
    sleep 3
  done
  kubectl -n "$PREFLIGHT_NAMESPACE" describe pvc hypercdr-storage-preflight >&2 || true
  kubectl -n "$PREFLIGHT_NAMESPACE" get events --sort-by=.lastTimestamp | tail -n 30 >&2 || true
  fail "Dynamic PVC provisioning did not bind within 120s for StorageClass ${STORAGE_CLASS}."
}

provider_huaweicloud_cce_connectivity_preflight() {
  log_info "Checking Agent WebSocket and TLS connectivity from a CCE Worker Pod"
  cat <<YAML | kubectl_apply_retry >/dev/null
apiVersion: v1
kind: Pod
metadata: {name: hypercdr-platform-preflight, namespace: ${PREFLIGHT_NAMESPACE}}
spec:
  serviceAccountName: default
  automountServiceAccountToken: false
  restartPolicy: Never
${IMAGE_PULL_SECRETS_BLOCK}
  containers:
    - name: platform-check
      image: ${AGENT_IMAGE}
      imagePullPolicy: IfNotPresent
      env:
        - {name: HCDR_PLATFORM_ENDPOINT, value: "${ENDPOINT}"}
        - {name: HCDR_PLATFORM_PRIVATE_ENDPOINT, value: "${ENDPOINT_PRIVATE}"}
        - {name: HCDR_PLATFORM_PUBLIC_ENDPOINT, value: "${ENDPOINT_PUBLIC}"}
        - {name: HCDR_PLATFORM_TLS_INSECURE_SKIP_VERIFY, value: "false"}
        - {name: HCDR_PLATFORM_CA_FILE, value: "/etc/hypercdr/platform-ca/ca.crt"}
        - {name: HCDR_PLATFORM_PREFLIGHT_ONLY, value: "true"}
      volumeMounts:
        - {name: platform-ca, mountPath: /etc/hypercdr/platform-ca, readOnly: true}
  volumes:
    - name: platform-ca
      configMap: {name: hypercdr-platform-ca}
YAML
  local deadline=$((SECONDS + 60)) phase
  while [[ $SECONDS -lt $deadline ]]; do
    phase="$(kubectl -n "$PREFLIGHT_NAMESPACE" get pod hypercdr-platform-preflight -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$phase" == "Succeeded" ]] && { log_ok "Agent WebSocket and TLS connectivity preflight passed"; return 0; }
    if [[ "$phase" == "Failed" ]]; then
      kubectl -n "$PREFLIGHT_NAMESPACE" logs hypercdr-platform-preflight >&2 || true
      fail "A CCE Worker Pod could not establish a trusted WebSocket connection to the control plane. Check VPC routing, security groups, NAT, endpoint addresses, and certificate SANs."
    fi
    sleep 2
  done
  kubectl -n "$PREFLIGHT_NAMESPACE" describe pod hypercdr-platform-preflight >&2 || true
  kubectl -n "$PREFLIGHT_NAMESPACE" logs hypercdr-platform-preflight >&2 || true
  fail "Agent WebSocket connectivity preflight timed out after 60s."
}

provider_huaweicloud_cce_run_preflight() {
  provider_huaweicloud_cce_dynamic_pvc_preflight
  provider_huaweicloud_cce_connectivity_preflight
}

provider_huaweicloud_cce_install_platform_trust() {
  kubectl -n "$NAMESPACE" create configmap hypercdr-platform-ca --from-file=ca.crt="$platform_ca_file" --dry-run=client -o yaml | kubectl_apply_retry
  log_ok "Platform TLS certificate is pinned for Agent connections"
  rm -f "$platform_ca_file"
  platform_ca_file=""
}
