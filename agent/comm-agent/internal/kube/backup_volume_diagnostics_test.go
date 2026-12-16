package kube

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLonghornReplicaCapacityFailureMatchesExactVolume(t *testing.T) {
	log := "insufficient storage: disk on node worker does not have enough storage available for replica pvc-example with size 10737418240"
	if !longhornReplicaCapacityFailure(log, "pvc-example") || longhornReplicaCapacityFailure(log, "pvc-exam") || longhornReplicaCapacityFailure("failed to attach pvc-example", "pvc-example") {
		t.Fatal("capacity evidence must identify the exact temporary volume")
	}
}

func TestBackupVolumeDiagnosticsLiveReadOnly(t *testing.T) {
	backup := os.Getenv("HCDR_DIAGNOSTIC_BACKUP_NAME")
	if backup == "" {
		t.Skip("no existing failed backup selected")
	}
	reader, err := NewDynamicManifestApplier(os.Getenv("KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	progress, err := reader.GetBackupVolumeProgress(ctx, "hypercdr-agent", backup)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range progress.Items {
		for _, event := range item.Diagnostics {
			if strings.Contains(event, "Longhorn reported insufficient storage") {
				t.Logf("%s/%s: %s", item.Namespace, item.Volume, event)
				return
			}
		}
	}
	t.Fatalf("no volume-scoped capacity evidence: %+v", progress.Items)
}
