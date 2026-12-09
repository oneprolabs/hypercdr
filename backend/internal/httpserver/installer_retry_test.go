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
