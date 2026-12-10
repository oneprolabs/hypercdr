package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func (a *DynamicManifestApplier) RetryTemporaryBackupCleanup(ctx context.Context, namespace, name, taskID string) error {
	if namespace == "" || name == "" || taskID == "" {
		return fmt.Errorf("temporary cleanup requires a namespace, backup name and task ID")
	}
	backup, err := a.client.Resource(consistencyBackups).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	moveData, _, _ := unstructured.NestedBool(backup.Object, "spec", "snapshotMoveData")
	if !moveData || backup.GetUID() == "" || backup.GetLabels()["hypercdr.io/managed-by"] != "hypercdr" ||
		backup.GetLabels()["hypercdr.io/task-id"] != taskID {
		return fmt.Errorf("temporary cleanup backup identity does not match")
	}

	uploads := a.client.Resource(backupDataUploads).Namespace(namespace)
	items, err := uploads.List(ctx, metav1.ListOptions{LabelSelector: "velero.io/backup-uid=" + string(backup.GetUID())})
	if err != nil {
		return err
	}
	for i := range items.Items {
		upload := &items.Items[i]
		if !metav1.IsControlledBy(upload, backup) || upload.GetLabels()["hypercdr.io/managed-by"] != "hypercdr" ||
			upload.GetAnnotations()["hypercdr.io/temporary-cleanup-status"] == "completed" {
			continue
		}
		phase, _, _ := unstructured.NestedString(upload.Object, "status", "phase")
		switch phase {
		case "Completed", "Failed", "Canceled":
		default:
			continue
		}
		// The annotation update enqueues the existing Velero cleanup controller.
		patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
			"uid": upload.GetUID(), "resourceVersion": upload.GetResourceVersion(),
			"annotations": map[string]string{"hypercdr.io/temporary-cleanup-retry-at": time.Now().UTC().Format(time.RFC3339Nano)},
		}})
		if err != nil {
			return err
		}
		if _, err := uploads.Patch(ctx, upload.GetName(), types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			return err
		}
	}
	return a.CleanupTerminalBackupSnapshots(ctx, namespace)
}
