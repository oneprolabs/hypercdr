package httpserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerApplyRetryPreservesManifestAndServerSideOptions(t *testing.T) {
	start := strings.Index(installScriptTemplate, "kubectl_retry() {")
	if start < 0 {
		t.Fatal("retry helpers missing")
	}
	end := strings.Index(installScriptTemplate[start:], "\npreflight_image_pull() {")
	if end < 0 {
		t.Fatal("retry helpers missing")
	}
	helpers := installScriptTemplate[start : start+end]
	line := ""
	for _, candidate := range strings.Split(installScriptTemplate, "\n") {
		if strings.Contains(candidate, "create serviceaccount default --dry-run=client") {
			line = candidate
		}
	}
	if line == "" {
		t.Fatal("preflight service account apply missing")
	}
	for _, fail := range []string{"once", "always"} {
		t.Run(fail, func(t *testing.T) {
			dir := t.TempDir()
			script := `set -euo pipefail
log_warn() { :; }
log_error() { :; }
sleep() { :; }
PREFLIGHT_NAMESPACE=test-preflight
kubectl() {
 if [[ "$*" == *"create serviceaccount"* ]]; then
  printf 'apiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: default\n  namespace: test-preflight\n'
  return 0
 fi
 [[ "$1" == apply ]] || return 90
 printf '%s\n' "$*" >> "$CAPTURE/args"
 local manifest="${!#}"
 cat "$manifest" >> "$CAPTURE/bodies"
 printf '%s\n' "$manifest" >> "$CAPTURE/files"
 if [[ "$FAIL_MODE" == always || ! -f "$CAPTURE/failed" ]]; then
  touch "$CAPTURE/failed"
  return 1
 fi
}
` + helpers + "\n" + line
			cmd := exec.Command("bash", "-c", script)
			cmd.Env = append(os.Environ(), "CAPTURE="+dir, "FAIL_MODE="+fail, "TMPDIR="+dir)
			out, err := cmd.CombinedOutput()
			if (err != nil) != (fail == "always") {
				t.Fatalf("exit: %v %s", err, out)
			}
			args, _ := os.ReadFile(filepath.Join(dir, "args"))
			bodies, _ := os.ReadFile(filepath.Join(dir, "bodies"))
			files, _ := os.ReadFile(filepath.Join(dir, "files"))
			want := 2
			if fail == "always" {
				want = 5
			}
			if strings.Count(string(args), "apply --server-side --field-manager=hypercdr-preflight -f ") != want || strings.Count(string(bodies), "namespace: test-preflight") != want {
				t.Fatalf("manifest/arguments lost: args=%s bodies=%s", args, bodies)
			}
			for _, file := range strings.Fields(string(files)) {
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("temporary manifest retained: %s", file)
				}
			}
		})
	}
}

func TestInstallerImagePreflightRetriesPullsOnAllProviders(t *testing.T) {
	start := strings.Index(installScriptTemplate, "preflight_image_pull() {")
	end := strings.Index(installScriptTemplate, "\ncheck_existing_velero_installation() {")
	if start < 0 || end <= start {
		t.Fatal("image probe helpers missing")
	}
	if strings.Contains(installScriptTemplate, "check_registry_host") {
		t.Fatal("installer-host DNS must not gate installation")
	}
	core, err := installerModuleFS.ReadFile("installers/core-preflight.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"native-kubernetes", "huaweicloud-cce", "openshift"} {
		for _, tc := range []struct {
			mode    string
			probes  int
			success bool
		}{
			{"success", 1, true},
			{"recover", 3, true},
			{"failure", 3, false},
			{"timeout", 3, false},
			{"invalid", 1, false},
			{"skip", 0, true},
		} {
			t.Run(provider+"/"+tc.mode, func(t *testing.T) {
				dir := t.TempDir()
				const prelude = `set -euo pipefail
log_info() { printf '%s\n' "$*"; }
log_warn() { printf '%s\n' "$*"; }
log_error() { printf '%s\n' "$*" >&2; }
log_ok() { printf '%s\n' "$*"; }
unset SECONDS
SECONDS=0
sleep() { SECONDS=$((SECONDS + $1)); }
PREFLIGHT_NAMESPACE=isolated
IMAGE_PULL_SECRETS_BLOCK=''
AGENT_IMAGE=registry.example/agent:test
IMAGE_PULL_PREFLIGHT=true
[[ "$MODE" != skip ]] || IMAGE_PULL_PREFLIGHT=false
kubectl_apply_retry() { cat >> "$CAPTURE/probes"; }
kubectl() {
  case "$3" in
    get)
      case "$MODE" in
        success) echo 'pod-uid|node-a|Running|||' ;;
        recover)
          if [[ "$5" == *-3 ]]; then echo 'pod-uid|node-a|Succeeded|||'
          else echo 'pod-uid|node-a|Pending|ErrImagePull||lookup registry.example: timeout'; fi ;;
        failure) echo 'pod-uid|node-a|Pending|ImagePullBackOff||lookup registry.example: timeout' ;;
        timeout) echo 'pod-uid|node-a|Pending|||' ;;
        invalid) echo 'pod-uid|node-a|Pending|InvalidImageName||invalid reference' ;;
      esac ;;
    delete) echo "$5" >> "$CAPTURE/deletions" ;;
    describe) echo "described $5" ;;
    *) return 90 ;;
  esac
}
`
				script := prelude + installScriptTemplate[start:end] + "\n" + string(core) + "\nrun_image_pull_preflights\n"
				cmd := exec.Command("bash", "-c", script)
				cmd.Env = append(os.Environ(), "CAPTURE="+dir, "MODE="+tc.mode, "CLUSTER_TYPE="+provider)
				output, err := cmd.CombinedOutput()
				if (err == nil) != tc.success {
					t.Fatalf("unexpected result: %v\n%s", err, output)
				}
				probes, _ := os.ReadFile(filepath.Join(dir, "probes"))
				deletions, _ := os.ReadFile(filepath.Join(dir, "deletions"))
				if strings.Count(string(probes), "kind: Pod") != tc.probes || len(strings.Fields(string(deletions))) != tc.probes {
					t.Fatalf("expected %d created and deleted probes: %s", tc.probes, output)
				}
				if tc.mode == "failure" && (!strings.Contains(string(output), "node-a") || !strings.Contains(string(output), "lookup registry.example: timeout") || !strings.Contains(string(output), "described hypercdr-registry-check-3")) {
					t.Fatalf("missing final pull diagnostics: %s", output)
				}
			})
		}
	}
}
