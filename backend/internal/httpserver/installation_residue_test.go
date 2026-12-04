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
INTERACTIVE=true
SCENARIO="$1"
LOG="$2"
DELETED=false
fail() { echo "ERROR: $*"; exit 1; }
log_warn() { echo "$*"; }
log_ok() { echo "$*"; }
confirm_installation_residue_cleanup() {
  echo prompt >> "$LOG"
  if [[ "$SCENARIO" == declined ]]; then fail 'Cleanup declined'; fi
  if [[ "$SCENARIO" == credential-race ]]; then touch "$LOG.credential"; fi
}
kubectl() {
  if [[ "$*" == 'get deployments -A '* ]]; then
    if [[ "$SCENARIO" == list-error ]]; then return 1; fi
    if [[ "$SCENARIO" == other-namespace ]]; then echo other-agent
    elif [[ "$SCENARIO" != fresh && "$SCENARIO" != orphan-secret ]]; then echo hypercdr-agent; fi
    return
  fi
  if [[ "$1" == delete ]]; then
    local body
    body="$(cat)"
    [[ "$*" == *--raw* && "$body" == *'"uid":"uid-'* && "$body" == *'"resourceVersion":"12"'* ]] || exit 91
    echo "$* $body" >> "$LOG"
    if [[ "$SCENARIO" == delete-conflict ]]; then return 1; fi
    if [[ "$*" == *deployments/hypercdr-comm-agent* ]]; then touch "$LOG.deployment-deleted"; fi
    return
  fi
  if [[ "$*" == *' wait '* ]]; then return; fi
  if [[ "$*" == *'get deployment/velero '* || "$*" == *'get daemonset/node-agent '* ]]; then
    if [[ "$SCENARIO" == unowned-backend ]]; then echo '|backend-uid'
    elif [[ "$SCENARIO" == backend-error ]]; then return 1
    else echo 'hypercdr|backend-uid'; fi
    return
  fi
  if [[ "$*" == *'get secret/hypercdr-agent-bootstrap secret/hypercdr-agent-credential pvc/hypercdr-agent-state'* ]]; then
    if [[ "$SCENARIO" == orphan-secret ]]; then echo secret/hypercdr-agent-bootstrap; fi
    return
  fi
  if [[ "$*" == *'-o name'* ]]; then echo "$4"; return; fi
  local kind="$4" name="$5" format="$8"
  case "$kind/$name" in
    secret/hypercdr-agent-credential)
      if [[ "$SCENARIO" == registered || -f "$LOG.credential" ]]; then echo credential-uid; fi ;;
    configmap/hypercdr-install-state)
      if [[ "$SCENARIO" == fresh || "$SCENARIO" == orphan-secret ]]; then return
      elif [[ "$format" == *'.metadata.uid}'* ]]; then echo state-uid
      elif [[ "$SCENARIO" == old-install ]]; then :
      elif [[ "$SCENARIO" == completed-marker ]]; then echo 'hypercdr|registered'
      elif [[ "$SCENARIO" == marker-error ]]; then return 1
      else echo 'hypercdr|installing'; fi ;;
    deployment/hypercdr-comm-agent)
      if [[ -f "$LOG.deployment-deleted" || "$SCENARIO" == missing-deployment ]]; then return; fi
      if [[ "$format" == *'.metadata.resourceVersion}'* ]]; then echo 'uid-deployment|12|hypercdr||'
      elif [[ "$SCENARIO" == ready ]]; then echo 'hypercdr|1|hypercdr-agent'
      elif [[ "$SCENARIO" == unowned-deployment ]]; then echo '|0|foreign'
      else echo 'hypercdr|0|hypercdr-agent'; fi ;;
    secret/hypercdr-agent-bootstrap)
      if [[ "$format" == *'.metadata.resourceVersion}'* ]]; then echo 'uid-bootstrap|12|hypercdr||'
      elif [[ "$SCENARIO" == unowned-bootstrap ]]; then echo '|bootstrap-uid'
      else echo 'hypercdr|bootstrap-uid'; fi ;;
    pvc/hypercdr-agent-state)
      if [[ "$SCENARIO" == missing-pvc ]]; then return; fi
      if [[ "$format" == *'.metadata.resourceVersion}'* ]]; then
        if [[ "$SCENARIO" == pvc-race ]]; then echo 'uid-pvc|12|hypercdr|Bound|business-pv'
        else echo 'uid-pvc|12|hypercdr|Pending|'; fi
      elif [[ "$SCENARIO" == bound-pvc ]]; then echo 'hypercdr|Bound|existing-pv'
      elif [[ "$SCENARIO" == unowned-pvc ]]; then echo '|Pending|'
      else echo 'hypercdr|Pending|'; fi ;;
    *) echo "unexpected kubectl: $*" >&2; exit 92 ;;
  esac
}
check_existing_agent_installation
if [[ "$SCENARIO" == fresh ]]; then [[ "$RESIDUAL_INSTALLATION_CLEANED" == false ]]
else [[ "$RESIDUAL_INSTALLATION_CLEANED" == true ]]; fi
`

func TestInstallationResidueSafety(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		success bool
		deletes int
	}{
		{"accepted", true, 3},
		{"fresh", true, 0},
		{"orphan-secret", false, 0},
		{"missing-deployment", true, 2},
		{"missing-pvc", true, 2},
		{"registered", false, 0},
		{"ready", false, 0},
		{"completed-marker", false, 0},
		{"old-install", false, 0},
		{"marker-error", false, 0},
		{"list-error", false, 0},
		{"other-namespace", false, 0},
		{"unowned-deployment", false, 0},
		{"unowned-bootstrap", false, 0},
		{"unowned-pvc", false, 0},
		{"unowned-backend", false, 0},
		{"backend-error", false, 0},
		{"bound-pvc", false, 0},
		{"declined", false, 0},
		{"credential-race", false, 0},
		{"delete-conflict", false, 1},
		{"pvc-race", false, 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "operations")
			output, err := exec.Command("bash", "-c", installationResidueHarness, "test", scenario.name, logPath).CombinedOutput()
			if (err == nil) != scenario.success {
				t.Fatalf("success=%v, error=%v: %s", scenario.success, err, output)
			}
			operations, _ := os.ReadFile(logPath)
			if got := strings.Count(string(operations), "delete --raw"); got != scenario.deletes {
				t.Fatalf("deletes=%d, want %d: %s\n%s", got, scenario.deletes, operations, output)
			}
			for _, forbidden := range []string{"delete namespace", "storageclasses", "customresourcedefinitions", "clusterroles", "business-pv", "existing-pv", "secrets/hypercdr-agent-credential"} {
				if strings.Contains(string(operations), forbidden) {
					t.Fatalf("unsafe cleanup: %s", operations)
				}
			}
		})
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

func TestInstallationFailureRetainsTargetNamespaceAndCredentials(t *testing.T) {
	_, remainder, found := strings.Cut(installScriptTemplate, "rollback_failed_registration() {")
	if !found {
		t.Fatal("registration failure handler is missing")
	}
	body, _, found := strings.Cut(remainder, "\n}\n")
	if !found {
		t.Fatal("registration failure handler boundary is missing")
	}
	script := `set -euo pipefail
LOG="$1"
NAMESPACE=hypercdr-agent
NAMESPACE_EXISTS=false
AGENT_DEPLOYMENT_EXISTS=false
PREFLIGHT_NAMESPACE=hypercdr-preflight-test
platform_ca_file=''
provider_rollback_backup_backend() { :; }
log_warn() { :; }
log_ok() { :; }
kubectl() { echo "$*" >> "$LOG"; }
rollback_failed_registration() {` + body + "\n}\nrollback_failed_registration\n"
	logPath := filepath.Join(t.TempDir(), "operations")
	output, err := exec.Command("bash", "-c", script, "test", logPath).CombinedOutput()
	if err != nil {
		t.Fatalf("failure handler failed: %v: %s", err, output)
	}
	operations, err := os.ReadFile(logPath)
	if err != nil || strings.TrimSpace(string(operations)) != "delete namespace hypercdr-preflight-test --ignore-not-found --wait=false" {
		t.Fatalf("failure handler changed target or shared resources: %s, error %v", operations, err)
	}
	for _, expected := range []string{
		"--from-literal=state=installing",
		`patch configmap hypercdr-install-state --type=merge -p '{"data":{"state":"registered"}}'`,
		"check_existing_agent_installation",
	} {
		if !strings.Contains(installScriptTemplate, expected) {
			t.Fatalf("installer state integration missing %q", expected)
		}
	}
}
