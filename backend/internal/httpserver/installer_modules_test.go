package httpserver

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCCEInstallerKubernetesVersionAlignment(t *testing.T) {
	for _, scenario := range []struct {
		name, server, client, download string
		rejected                       bool
	}{
		{"aligned 136", "v1.36.2-r0-36.0.13.6", "v1.36.0", "", false},
		{"vendor suffix", "v1.36.2-r0-36.0.13.6", "v1.35.0", "v1.36.2", false},
		{"existing 135", "v1.35.3", "v1.35.0", "", false},
		{"future version", "v1.37.0", "v1.37.0", "", true},
		{"old version", "v1.26.9", "v1.26.9", "", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			script := `set -euo pipefail
source installers/huaweicloud-cce.sh
fail() { echo "$*" >&2; exit 1; }
log_ok() { :; }
log_info() { :; }
kubectl() {
  if [[ "$*" == *--client* ]]; then
    printf '{"clientVersion":{"gitVersion":"%s"}}\n' "$CLIENT"
  else
    printf '{"serverVersion":{"gitVersion":"%s"}}\n' "$SERVER"
  fi
}
provider_huaweicloud_cce_download_kubectl() { printf 'download=%s\n' "$1"; }
SERVER="$1"
CLIENT="$2"
provider_huaweicloud_cce_align_kubectl_version
`
			output, err := exec.Command("bash", "-c", script, "test", scenario.server, scenario.client).CombinedOutput()
			if (err != nil) != scenario.rejected {
				t.Fatalf("unexpected result: %v: %s", err, output)
			}
			if scenario.download != "" && !strings.Contains(string(output), "download="+scenario.download+"\n") {
				t.Fatalf("wrong kubectl download version: %s", output)
			}
			if scenario.download == "" && strings.Contains(string(output), "download=") {
				t.Fatalf("unexpected kubectl download: %s", output)
			}
		})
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
