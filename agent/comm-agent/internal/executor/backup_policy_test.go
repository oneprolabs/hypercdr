package executor

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/internal/velero"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

func TestBackupSubmissionSelectsNativeVolumePolicy(t *testing.T) {
	for _, mode := range []string{"snapshot-crash-consistent", "live-filesystem"} {
		t.Run(mode, func(t *testing.T) {
			manifest, err := velero.BuildBackupManifest(velero.BackupBuildInput{TaskID: "task", Command: protocol.BackupCommand{SourceNamespace: "app", DataProtectionMode: mode}})
			if err != nil {
				t.Fatal(err)
			}
			applier := &snapshotPreflightApplier{}
			if err := (KubernetesBackupExecutor{applier: applier}).SubmitBackup(context.Background(), manifest); err != nil {
				t.Fatal(err)
			}
			action := "fs-backup"
			if mode == "snapshot-crash-consistent" {
				action = "snapshot"
			}
			if len(applier.manifests) != 2 {
				t.Fatalf("expected policy and backup, got %d", len(applier.manifests))
			}
			cm := applier.manifests[0]
			if cm["kind"] != "ConfigMap" || !strings.Contains(cm["data"].(map[string]any)["policy.yaml"].(string), "type: "+action+"\n") {
				t.Fatalf("wrong policy: %#v", cm)
			}
			ref := applier.last(t)["spec"].(map[string]any)["resourcePolicy"].(map[string]any)
			if ref["kind"] != "configmap" || ref["name"] != cm["metadata"].(map[string]any)["name"] {
				t.Fatalf("wrong reference: %#v", ref)
			}
			if manifest.Spec.ResourcePolicy != nil {
				t.Fatal("mutated caller manifest")
			}
		})
	}
}

type deniedPolicyApplier struct{ fakeManifestApplier }

func (a *deniedPolicyApplier) ApplyManifest(_ context.Context, m kube.Manifest) (kube.AppliedObject, error) {
	a.manifests = append(a.manifests, m)
	return kube.AppliedObject{}, fmt.Errorf("permission denied")
}
func TestBackupPolicyFailureDoesNotSubmitBackup(t *testing.T) {
	a := &deniedPolicyApplier{}
	manifest, err := velero.BuildBackupManifest(velero.BackupBuildInput{Command: protocol.BackupCommand{SourceNamespace: "app"}})
	if err != nil {
		t.Fatal(err)
	}
	err = (KubernetesBackupExecutor{applier: a}).SubmitBackup(context.Background(), manifest)
	if err == nil || !strings.Contains(err.Error(), "volume policy") || len(a.manifests) != 1 || a.manifests[0]["kind"] != "ConfigMap" {
		t.Fatalf("backup was not stopped: %v %#v", err, a.manifests)
	}
}

func TestCustomBackupPolicyIsScopedToBackup(t *testing.T) {
	applier := &snapshotPreflightApplier{}
	executor := KubernetesBackupExecutor{applier: applier}
	for index, name := range []string{"backup-first", "backup-second"} {
		manifest, err := velero.BuildBackupManifest(velero.BackupBuildInput{
			Command: protocol.BackupCommand{
				SourceNamespace: "app", VeleroBackupName: name, DataProtectionMode: "live-filesystem",
				ResourceSelection: protocol.ResourceSelection{Mode: "exclude", IncludeRules: []protocol.ResourceFilterRule{
					{Mode: "object", Resource: "ConfigMap", Names: []string{name}},
				}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := executor.SubmitBackup(context.Background(), manifest); err != nil {
			t.Fatal(err)
		}
		policy := applier.manifests[index*2]
		ref := applier.last(t)["spec"].(map[string]any)["resourcePolicy"].(map[string]any)
		if policy["metadata"].(map[string]any)["name"] != name || ref["name"] != name ||
			!strings.Contains(policy["data"].(map[string]any)["policy.yaml"].(string), "names: ["+name+"]") {
			t.Fatalf("backup %s does not reference its own policy", name)
		}
	}
}
