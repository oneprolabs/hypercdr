package httpserver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const installationResidueHarness = `set -euo pipefail
source installers/installation-residue.sh
NAMESPACE=hypercdr-agent
AGENT_RBAC_NAME=hypercdr-agent
VELERO_RBAC_NAME=hypercdr-velero
INTERACTIVE=true
SCENARIO="$1"
LOG="$2"
fail() { echo "ERROR: $*"; exit 1; }
log_warn() { echo "$*"; }
log_ok() { echo "$*"; }
confirm_installation_residue_cleanup() {
  echo prompt >> "$LOG"
  if [[ "$SCENARIO" == declined ]]; then fail 'Cleanup declined'; fi
  if [[ "$SCENARIO" == credential-race ]]; then touch "$LOG.credential"; fi
}
kubectl() {
  if [[ "$*" == 'get secrets -A '* ]]; then
    [[ "$SCENARIO" != registered-other ]] || echo other-agent
    return 0
  fi
  if [[ "$*" == 'get deployments -A '* ]]; then
    if [[ "$SCENARIO" == list-error ]]; then return 1; fi
    [[ "$SCENARIO" != other-namespace ]] || echo other-agent
    return 0
  fi
  if [[ "$1" == api-resources ]]; then
    printf '%s\n' deployments.apps persistentvolumeclaims configmaps
    return
  fi
  if [[ "$1" == delete || "$*" == '-n hypercdr-agent delete '* ]]; then
    if [[ "$*" == *--raw* ]]; then
      local body; body="$(cat)"
      [[ "$body" == *'"uid":"uid-'* && "$body" == *'"resourceVersion":"12"'* ]] || exit 91
      if [[ "$SCENARIO" == delete-conflict ]]; then return 1; fi
      echo "$* $body" >> "$LOG"
    else
      echo "$*" >> "$LOG"
      if [[ "$SCENARIO" == credential-on-stop ]]; then touch "$LOG.credential"; fi
    fi
    return
  fi
  if [[ "$1" == wait ]]; then
    echo "$*" >> "$LOG"
    if [[ "$SCENARIO" == pv-timeout && "$*" == *pv/* ]]; then return 1; fi
    return 0
  fi
  if [[ "$*" == 'get pv '* ]]; then
    if [[ "$SCENARIO" == retained-pv ]]; then echo 'hypercdr-agent|hypercdr-agent-state|Retain'
    else echo 'hypercdr-agent|hypercdr-agent-state|Delete'; fi
    return
  fi
  if [[ "$*" == 'get namespace '* || "$*" == 'get clusterrole '* ]]; then echo 'uid-resource|12'; return; fi
  if [[ "$*" == 'get clusterrolebinding '* ]]; then
    if [[ "$*" == *resourceVersion* ]]; then echo 'uid-binding|12'
    elif [[ "$SCENARIO" == foreign-rbac ]]; then echo 'hypercdr-agent|ServiceAccount:foreign:other,'
    else echo "$3|ServiceAccount:hypercdr-agent:hypercdr-agent,"; fi
    return
  fi
  if [[ "$*" == 'get clusterrolebindings '* ]]; then
    [[ "$SCENARIO" != shared-role ]] || echo 'foreign-binding|hypercdr-agent'
    return 0
  fi
  if [[ "$*" == *'get deployment/hypercdr-comm-agent '* ]]; then
    [[ "$SCENARIO" == fresh || "$SCENARIO" == registered || "$SCENARIO" == registered-other ]] || echo deployment/hypercdr-comm-agent
    return 0
  fi
  if [[ "$*" == *'get secret hypercdr-agent-credential '* ]]; then
    if [[ "$SCENARIO" == registered || -f "$LOG.credential" ]]; then echo credential-uid; fi
    return
  fi
  if [[ "$*" == *'get configmap hypercdr-install-state '* || "$*" == *'get deployment hypercdr-comm-agent '* || "$*" == *'get secret hypercdr-agent-bootstrap '* ]]; then
    if [[ "$SCENARIO" == unowned ]]; then echo foreign; else echo hypercdr; fi
    return
  fi
  if [[ "$*" == *'get pvc hypercdr-agent-state '* ]]; then
    if [[ "$SCENARIO" == bound-pvc || "$SCENARIO" == retained-pv || "$SCENARIO" == pv-timeout ]]; then echo existing-pv; fi
    return
  fi
  if [[ "$*" == *'get deployments.apps '* ]]; then
    if [[ "$SCENARIO" == inventory-error ]]; then return 1; fi
    echo 'hypercdr-comm-agent|hypercdr|'
    if [[ "$SCENARIO" == foreign-resource ]]; then echo 'business-app||'; fi
    return
  fi
  if [[ "$*" == *'get persistentvolumeclaims '* || "$*" == *'get configmaps '* ]]; then return; fi
  echo "unexpected kubectl: $*" >&2; exit 92
}
check_existing_agent_installation
`

func TestInstallationResidueSafety(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		success bool
		deletes int
	}{
		{"accepted", true, 5}, {"ready", true, 5}, {"bound-pvc", true, 5},
		{"fresh", true, 0}, {"registered", false, 0}, {"registered-other", false, 0},
		{"other-namespace", false, 0}, {"list-error", false, 0}, {"unowned", false, 0},
		{"inventory-error", false, 0}, {"foreign-resource", false, 0}, {"foreign-rbac", false, 0}, {"shared-role", false, 0},
		{"retained-pv", false, 0}, {"declined", false, 0}, {"credential-race", false, 0},
		{"credential-on-stop", false, 0}, {"delete-conflict", false, 0}, {"pv-timeout", false, 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "operations")
			output, err := exec.Command("bash", "-c", installationResidueHarness, "test", scenario.name, path).CombinedOutput()
			if (err == nil) != scenario.success {
				t.Fatalf("success=%v error=%v: %s", scenario.success, err, output)
			}
			operations, _ := os.ReadFile(path)
			if got := strings.Count(string(operations), "delete --raw"); got != scenario.deletes {
				t.Fatalf("deletes=%d want %d: %s\n%s", got, scenario.deletes, operations, output)
			}
			for _, forbidden := range []string{"storageclasses", "customresourcedefinitions", "secrets/hypercdr-agent-credential", "/persistentvolumes/"} {
				if strings.Contains(string(operations), forbidden) {
					t.Fatalf("unsafe cleanup: %s", operations)
				}
			}
			if (scenario.name == "fresh" || strings.HasPrefix(scenario.name, "registered")) && strings.Contains(string(operations), "prompt") {
				t.Fatalf("unexpected cleanup prompt: %s", operations)
			}
			if scenario.name == "bound-pvc" && !strings.Contains(string(operations), "pv/existing-pv") {
				t.Fatal("did not confirm PV deletion")
			}
			if scenario.name == "declined" && strings.Contains(string(operations), "delete") {
				t.Fatal("declining cleanup changed resources")
			}
			if strings.HasPrefix(scenario.name, "registered") && !strings.Contains(string(output), "already registered") {
				t.Fatalf("unclear registered message: %s", output)
			}
		})
	}
}

func TestInstallationResiduePreservesUnrelatedObjects(t *testing.T) {
	for _, entry := range []struct {
		resource, name, owner, parent string
		allowed                       bool
	}{
		{"deployments.apps", "hypercdr-comm-agent", "hypercdr", "", true},
		{"deployments.apps", "velero", "foreign", "", false},
		{"pods", "velero-123-abc", "", "ReplicaSet:velero-123:uid", true},
		{"pods", "velero-123-abc", "", "", false},
		{"persistentvolumeclaims", "business-data", "hypercdr", "", false},
		{"secrets", "hypercdr-agent-credential", "", "", false},
		{"backups.velero.io", "business-backup", "", "", false},
	} {
		cmd := exec.Command("bash", "-c", `source installers/installation-residue.sh; installation_residue_object_allowed "$1" "$2" "$3" "$4"`, "test", entry.resource, entry.name, entry.owner, entry.parent)
		if err := cmd.Run(); (err == nil) != entry.allowed {
			t.Fatalf("%+v: %v", entry, err)
		}
	}
}

func TestInstallationResidueNonInteractiveRefusesCleanup(t *testing.T) {
	for _, interactive := range []string{"false", "true"} {
		script := fmt.Sprintf(`set -euo pipefail
source installers/installation-residue.sh
fail() { echo "$*"; exit 1; }
INTERACTIVE=%s
confirm_installation_residue_cleanup
`, interactive)
		command := exec.Command("setsid", "bash", "-c", script)
		output, err := command.CombinedOutput()
		if err == nil || !strings.Contains(string(output), "no resources were deleted") {
			t.Fatalf("interactive=%s: %v: %s", interactive, err, output)
		}
	}
}

func TestInstallationResidueConfirmationDefaultsToNo(t *testing.T) {
	if _, err := exec.LookPath("script"); err != nil {
		t.Skip("script is required for a pseudo-terminal confirmation test")
	}
	for _, answer := range []string{"\n", "n\n", "yes\n", "y\n", "Y\n"} {
		t.Run(fmt.Sprintf("answer=%q", answer), func(t *testing.T) {
			command := exec.Command("script", "-q", "-e", "-c", `bash -c 'set -euo pipefail; source installers/installation-residue.sh; fail() { echo "$*"; exit 1; }; INTERACTIVE=true; confirm_installation_residue_cleanup; echo CONFIRMED'`, "/dev/null")
			command.Stdin = strings.NewReader(answer)
			output, err := command.CombinedOutput()
			accepted := answer == "y\n" || answer == "Y\n"
			if (err == nil) != accepted || strings.Contains(string(output), "CONFIRMED\r\n") != accepted {
				t.Fatalf("accepted=%v, error=%v: %s", accepted, err, output)
			}
			if !strings.Contains(string(output), "[y/N]") {
				t.Fatalf("default-No prompt missing: %s", output)
			}
		})
	}
}

func TestInstallationExitCleanup(t *testing.T) {
	_, remainder, found := strings.Cut(installScriptTemplate, "request_namespace_cleanup() {")
	if !found {
		t.Fatal("registration failure handler is missing")
	}
	body, _, found := strings.Cut(remainder, "\n}\n\ntrap ")
	if !found {
		t.Fatal("registration failure handler boundary is missing")
	}
	for _, tc := range []struct {
		name, status, started, rejected, credential string
		wantDelete                                  bool
	}{
		{"ordinary failure", "1", "false", "false", "", true},
		{"timeout before registration", "124", "false", "false", "", true},
		{"uncertain registration", "124", "true", "false", "", false},
		{"expired unused token", "1", "true", "true", "", true},
		{"existing credential", "1", "true", "true", "credential-uid", false},
		{"successful install", "0", "true", "false", "credential-uid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := `set -euo pipefail
NAMESPACE=hypercdr-agent
INSTALL_NAMESPACE_UID=namespace-uid
REGISTRATION_STARTED="$2"
REGISTRATION_REJECTED="$3"
export CREDENTIAL="$4"
provider_rollback_backup_backend() { :; }
installation_resource() { printf '%s' "$CREDENTIAL"; }
log_warn() { echo "$*"; }
log_ok() { echo "$*"; }
kubectl() {
  echo "$*" >&2
  cat >&2
}
request_namespace_cleanup() {` + body + "\n}\nfinish_installation \"$1\"\n"
			output, err := exec.Command("bash", "-c", script, "test", tc.status, tc.started, tc.rejected, tc.credential).CombinedOutput()
			if err != nil {
				t.Fatalf("cleanup failed: %v: %s", err, output)
			}
			operation := "delete --raw /api/v1/namespaces/hypercdr-agent"
			precondition := `"preconditions":{"uid":"namespace-uid"}`
			if strings.Contains(string(output), operation) != tc.wantDelete ||
				strings.Contains(string(output), precondition) != tc.wantDelete {
				t.Fatalf("unexpected cleanup operations: %s", output)
			}
		})
	}
}
