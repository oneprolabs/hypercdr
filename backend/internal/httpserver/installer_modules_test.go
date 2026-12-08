package httpserver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCCEInstallerPreservesExistingKubectl(t *testing.T) {
	for _, scenario := range []struct {
		name, server, client string
		rejected, warning    bool
	}{
		{"aligned 136", "v1.36.2-r0-36.0.13.6", "v1.36.0", false, false},
		{"one minor older", "v1.36.2-r0-36.0.13.6", "v1.35.0", false, false},
		{"one minor newer", "v1.35.3", "v1.36.0", false, false},
		{"CloudShell vendor client", "v1.36.2-r0-36.0.13.6", "v1.33.1-r0-33.0.1", false, true},
		{"unknown client version", "v1.36.2", "unknown", false, true},
		{"existing 135", "v1.35.3", "v1.35.0", false, false},
		{"future version", "v1.37.0", "v1.37.0", true, false},
		{"old version", "v1.26.9", "v1.26.9", true, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			script := `set -euo pipefail
source installers/huaweicloud-cce.sh
fail() { echo "$*" >&2; exit 1; }
log_ok() { :; }
log_info() { :; }
log_warn() { echo "warning=$*"; }
curl() { echo 'unexpected download' >&2; exit 90; }
kubectl() {
  if [[ "$*" == *--client* ]]; then
    printf '{"clientVersion":{"gitVersion":"%s"}}\n' "$CLIENT"
  else
    printf '{"serverVersion":{"gitVersion":"%s"}}\n' "$SERVER"
  fi
}
KUBECTL_BIN=/customer/bin/kubectl
KUBECONFIG=/customer/config
KUBECTL_CONTEXT=CloudShell
SERVER="$1"
CLIENT="$2"
provider_huaweicloud_cce_align_kubectl_version
[[ "$KUBECTL_BIN" == /customer/bin/kubectl ]]
[[ "$KUBECONFIG" == /customer/config && "$KUBECTL_CONTEXT" == CloudShell ]]
`
			output, err := exec.Command("bash", "-c", script, "test", scenario.server, scenario.client).CombinedOutput()
			if (err != nil) != scenario.rejected {
				t.Fatalf("unexpected result: %v: %s", err, output)
			}
			if strings.Contains(string(output), "warning=") != scenario.warning {
				t.Fatalf("unexpected version warning: %s", output)
			}
		})
	}
}

func TestCCEInstallerDependenciesDoNotInstallKubectl(t *testing.T) {
	clientDir := t.TempDir()
	clientPath := filepath.Join(clientDir, "kubectl")
	if err := os.WriteFile(clientPath, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, available := range []bool{true, false} {
		script := `set -euo pipefail
source installers/huaweicloud-cce.sh
fail() { echo "$*" >&2; exit 1; }
log_info() { :; }
curl() { echo 'unexpected download' >&2; exit 90; }
kubectl() { command "$KUBECTL_BIN" "$@"; }
type() {
  if [[ "$AVAILABLE" == false ]]; then return 1; fi
  builtin type "$@"
}
AVAILABLE="$1"
EXPECTED="$2"
PATH="$(dirname "$EXPECTED"):$PATH"
provider_huaweicloud_cce_prepare_dependencies
[[ "$KUBECTL_BIN" == "$EXPECTED" ]]
`
		output, err := exec.Command("bash", "-c", script, "test", fmt.Sprint(available), clientPath).CombinedOutput()
		if available && err != nil {
			t.Fatalf("existing client rejected: %v: %s", err, output)
		}
		if !available && (err == nil || !strings.Contains(string(output), "does not install or replace kubectl")) {
			t.Fatalf("missing client did not fail clearly: %v: %s", err, output)
		}
	}
}

func TestCCEInstallerReportsAPIErrorBeforeIdentityMismatch(t *testing.T) {
	for _, operation := range []string{"version", "provider IDs", "labels", "components"} {
		script := `set -euo pipefail
source installers/huaweicloud-cce.sh
fail() { echo "$*" >&2; exit 1; }
log_info() { :; }
KUBECTL_BIN=/customer/bin/kubectl
KUBECTL_CONTEXT=CloudShell
OPERATION="$1"
kubectl() {
  if [[ "$OPERATION" == 'labels' && "$*" != *--show-labels* ]]; then echo node-id; return 0; fi
  if [[ "$OPERATION" == 'components' && "$*" != *deployments,daemonsets* ]]; then echo node-id; return 0; fi
  echo 'tls: failed to find any PEM data in key input' >&2
  return 1
}
if [[ "$OPERATION" == version ]]; then
  provider_huaweicloud_cce_align_kubectl_version
else
  provider_huaweicloud_cce_verify
fi
`
		output, err := exec.Command("bash", "-c", script, "test", operation).CombinedOutput()
		if err == nil || !strings.Contains(string(output), "tls: failed to find any PEM data") || strings.Contains(string(output), "could not be verified as Huawei Cloud CCE") {
			t.Fatalf("API error misreported for %s: %v: %s", operation, err, output)
		}
	}
}

func TestCCEInstallerRecognizesCloudShellNodeLabels(t *testing.T) {
	script := `set -euo pipefail
source installers/huaweicloud-cce.sh
fail() { echo "$*" >&2; exit 1; }
log_info() { :; }
log_ok() { :; }
KUBECTL_BIN=/customer/bin/kubectl
KUBECTL_CONTEXT=CloudShell
kubectl() {
  case "$*" in
    *spec.providerID*) echo 2e1a5d9a-eee0-11f1-9d01-0255ac1000d4 ;;
    *--show-labels*) echo '192.168.0.154 Ready cce.cloud.com/cce-nodepool-id=,node.cce.io/billing-mode=post-paid' ;;
    *status.nodeInfo*) echo '192.168.0.154 linux amd64' ;;
    'auth can-i '*) echo yes ;;
    *cluster-config*) echo cce-test ;;
    *topology*) echo af-south-1 ;;
    *metadata.uid*) echo cluster-uid ;;
    *) echo 'unexpected query' >&2; return 1 ;;
  esac
}
provider_huaweicloud_cce_verify
[[ "$DETECTED_CLUSTER_NAME" == cce-test ]]
[[ "$DETECTED_CLOUD_CLUSTER_ID" == cluster-uid ]]
`
	output, err := exec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("CloudShell CCE identity rejected: %v: %s", err, output)
	}
	modules, err := assembledInstallerModules()
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"provider_huaweicloud_cce_download_kubectl", "https://dl.k8s.io/release/", "checksum-verified client"} {
		if strings.Contains(modules, forbidden) {
			t.Fatalf("installer still contains automatic client download: %s", forbidden)
		}
	}
}
func TestCCEInstallerReusesNativeInstallationHooks(t *testing.T) {
	script := `set -euo pipefail
source installers/native-kubernetes.sh
source installers/huaweicloud-cce.sh
log_warn() { echo "$*" >&2; }
log_info() { echo "$*" >&2; }
curl() { echo 'unexpected certificate download' >&2; exit 90; }
kubectl() { echo 'unexpected extra preflight resource' >&2; exit 91; }
for provider in native_kubernetes huaweicloud_cce; do
  PLATFORM_TLS_SKIP_VERIFY=unset
  platform_ca_file=unset
  "provider_${provider}_prepare_platform_trust"
  [[ "$PLATFORM_TLS_SKIP_VERIFY" == true && -z "$platform_ca_file" ]]
  "provider_${provider}_prepare_preflight"
  "provider_${provider}_run_preflight"
  "provider_${provider}_install_platform_trust"
done
`
	output, err := exec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("CCE installation hooks differ from Native: %v: %s", err, output)
	}
	if !strings.Contains(string(output), "Platform TLS certificate verification is skipped by the default installation policy") {
		t.Fatal("CCE compatibility TLS policy is not disclosed")
	}
	module, err := installerModuleFS.ReadFile("installers/huaweicloud-cce.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"PLATFORM_CA_URL", "dynamic_pvc_preflight", "connectivity_preflight", "/etc/os-release"} {
		if strings.Contains(string(module), forbidden) {
			t.Fatalf("CCE still imposes an extra installation prerequisite: %s", forbidden)
		}
	}
}

func TestInstallerProviderModulesExposeContractWithoutNativeCCELeakage(t *testing.T) {
	modules, err := assembledInstallerModules()
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{
		"provider_select_context", "provider_verify", "provider_prepare_platform_trust",
		"provider_prepare_preflight", "provider_run_preflight", "provider_install_platform_trust",
		"provider_install_backup_backend",
		"provider_rollback_backup_backend",
	} {
		if !strings.Contains(modules, hook+"()") {
			t.Fatalf("provider contract is missing %s", hook)
		}
	}
	nativeStart := strings.Index(modules, "# Native Kubernetes provider")
	cceStart := strings.Index(modules, "# Huawei Cloud CCE provider")
	openshiftStart := strings.Index(modules, "# OpenShift provider")
	if nativeStart < 0 || cceStart <= nativeStart || openshiftStart <= cceStart {
		t.Fatal("provider modules are not assembled in the declared order")
	}
	native := modules[nativeStart:cceStart]
	for _, forbidden := range []string{"dynamic_pvc", "platform_connectivity", "huaweicloud"} {
		if strings.Contains(strings.ToLower(native), forbidden) {
			t.Fatalf("Native provider contains CCE-specific behavior %q", forbidden)
		}
	}
	if !strings.Contains(native, `provider_native_kubernetes_select_context() { select_registration_kubeconfig; }`) {
		t.Fatal("Native provider does not use the shared kubeconfig selector")
	}
	openShift := modules[openshiftStart:]
	for _, required := range []string{"DataProtectionApplication", "noDefaultBackupLocation: true", "backupImages: false", "defaultVolumesToFSBackup: true", "uploaderType: kopia", "oadp-comm-agent", `NAMESPACE="openshift-adp"`, "formal installation", "existing OADP installation"} {
		if !strings.Contains(openShift, required) {
			t.Fatalf("OpenShift provider is missing %q", required)
		}
	}
}
