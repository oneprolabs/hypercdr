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
		{"default", nil, 124, []string{"budget=3600", "cleanup", "60 minute(s)"}},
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
