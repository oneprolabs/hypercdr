package httpserver

import (
	"os/exec"
	"strings"
	"testing"
)

func TestInstallerTimeoutSupervisor(t *testing.T) {
	worker := `printf 'budget=%s\n' "$HCDR_INSTALL_TIMEOUT_SECONDS"
trap 'echo cleanup; exit 124' TERM
while true; do sleep 0.05; done
`
	fastTimeout := strings.Replace(installTimeoutWrapperEnd, `"$((HCDR_INSTALL_TIMEOUT_SECONDS + 3))s"`, "0.25s", 1)
	for _, tc := range []struct {
		name string
		args []string
		code int
		want []string
	}{

		{"override", []string{"--timeout-minutes", "120"}, 124, []string{"budget=7200", "cleanup", "120 minute(s)"}},
		{"invalid", []string{"--timeout-minutes", "-1"}, 2, []string{"requires a positive integer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", append([]string{"-s", "--"}, tc.args...)...)
			cmd.Stdin = strings.NewReader(installTimeoutWrapper + worker + fastTimeout)
			output, err := cmd.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != tc.code {
				t.Fatalf("exit = %v, want %d: %s", err, tc.code, output)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(output), want) {
					t.Fatalf("missing %q: %s", want, output)
				}
			}
		})
	}
}

func TestInstallerDefaultHasNoTotalDeadline(t *testing.T) {
	worker := `test -z "${HCDR_INSTALL_DEADLINE:-}" && test -z "${HCDR_INSTALL_TIMEOUT_SECONDS:-}" && echo completed` + "\n"
	cmd := exec.Command("bash", "-s")
	cmd.Stdin = strings.NewReader(installTimeoutWrapper + worker + installTimeoutWrapperEnd)
	if output, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(output)) != "completed" {
		t.Fatalf("default supervisor assigned a deadline or prevented completion: %s %v", output, err)
	}
}

func TestInstallerCleanupCommandsReturnTheirOwnStatus(t *testing.T) {
	_, rest, _ := strings.Cut(installScriptTemplate, "run_before_install_deadline() {")
	body, _, _ := strings.Cut(rest, "\n}\n")
	cmd := exec.Command("bash", "-c", "run_before_install_deadline() {"+body+"\n}\n"+`
INSTALL_CLEANING=true
trap 'run_before_install_deadline true; echo "cleanup status=$?"' EXIT
exit 1
`)
	output, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || !strings.Contains(string(output), "cleanup status=0") {
		t.Fatalf("unexpected installer or cleanup status: %v: %s", err, output)
	}
}

func TestInstallerDoesNotRetryAfterDeadline(t *testing.T) {
	_, rest, _ := strings.Cut(installScriptTemplate, "kubectl_retry() {")
	body, _, _ := strings.Cut(rest, "\n}\n")
	cmd := exec.Command("bash", "-c", "kubectl_retry() {"+body+"\n}\n"+`
expire() { return 124; }
sleep() { echo unexpected-retry; exit 99; }
kubectl_retry expire
`)
	output, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 124 || len(output) != 0 {
		t.Fatalf("unexpected deadline retry behavior: %v: %s", err, output)
	}
}

func TestInstallerImagePreflightWaitsForObservedPull(t *testing.T) {
	start := strings.Index(installScriptTemplate, "preflight_image_pull_observation() {")
	end := strings.Index(installScriptTemplate, "\ncheck_existing_velero_installation() {")
	if start < 0 || end <= start {
		t.Fatal("could not extract image preflight helpers")
	}
	for _, outcome := range []struct {
		name string
		mock string
		want string
	}{
		{"slow pull succeeds", "Pulled", "state=0 elapsed=300"},
		{"slow pull reports failure", "ErrImagePull", "state=2 elapsed=300"},
		{"unscheduled probe stalls", "Unscheduled", "state=2 elapsed=120"},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			setup := `
unset SECONDS
SECONDS=0
log_info() { :; }
log_warn() { :; }
log_error() { :; }
sleep() { SECONDS=$((SECONDS + 60)); }
kubectl_apply_retry() { cat >/dev/null; }
kubectl() {
  if [[ "$*" == *"get events"* ]]; then
    printf 'Scheduled\nPulling\n'
  elif [[ "$MOCK" == Unscheduled ]]; then
    printf 'probe-uid||Pending|||'
  elif ((SECONDS < 300)); then
    printf 'probe-uid|worker|Pending|ContainerCreating||'
  elif [[ "$MOCK" == Pulled ]]; then
    printf 'probe-uid|worker|Succeeded||Completed|'
  else
    printf 'probe-uid|worker|Pending|ErrImagePull||'
  fi
}
`
			run := `
preflight_image_pull_attempt probe image '' test
printf 'state=%s elapsed=%s\n' "$?" "$SECONDS"
`
			cmd := exec.Command("bash", "-c", "MOCK="+outcome.mock+"\n"+setup+installScriptTemplate[start:end]+run)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), outcome.want) {
				t.Fatalf("output=%q error=%v, want %q", output, err, outcome.want)
			}
		})
	}
}

func TestInstallerRolloutDistinguishesAnUnobservablePull(t *testing.T) {
	start := strings.Index(installScriptTemplate, "rollout_has_unobservable_image_pull() {")
	end := strings.Index(installScriptTemplate, "\nwait_agent_registration() {")
	if start < 0 || end <= start {
		t.Fatal("could not extract rollout helpers")
	}
	for _, tc := range []struct {
		name, mode, limit, want string
	}{
		{"slow default rollout completes", "slow", "", "result=0 elapsed=720"},
		{"explicit readiness limit applies", "slow", "600s", "result=1 elapsed=600"},
		{"another pod reports a pull error", "failed", "", "result=1 elapsed=600"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := `
unset SECONDS
SECONDS=0
NAMESPACE=test
log_info() { :; }
log_ok() { :; }
log_warn() { :; }
log_error() { :; }
diagnose_rollout_failure() { :; }
wait_timeout_seconds() { echo 600; }
sleep() { SECONDS=$((SECONDS + 60)); }
preflight_image_pull_observation() { [[ "$2" == pulling-uid ]]; }
kubectl() {
  case "$*" in
    *"rollout status"*) (( SECONDS >= 720 ));;
    *"get pods"*"jsonpath"*)
      printf 'pulling-uid|Pending|ContainerCreating,\n'
      if [[ "$MOCK" == failed ]]; then
        printf 'failed-uid|Pending|ImagePullBackOff,\n'
      fi
      ;;
    *"get pods"*) printf 'agent 0/1 ContainerCreating\n';;
  esac
}
`
			run := `
wait_for_rollout deployment agent app=agent Agent
printf 'result=%s elapsed=%s\n' "$?" "$SECONDS"
`
			cmd := exec.Command("bash", "-c", "MOCK="+tc.mode+"\nWAIT_TIMEOUT="+tc.limit+"\n"+setup+installScriptTemplate[start:end]+run)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), tc.want) {
				t.Fatalf("output=%q error=%v, want %q", output, err, tc.want)
			}
		})
	}
}
