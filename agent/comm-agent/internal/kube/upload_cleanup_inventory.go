package kube

import (
	"context"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var backupDataUploads = schema.GroupVersionResource{Group: "velero.io", Version: "v2alpha1", Resource: "datauploads"}

func hasManagedSnapshotBackups(items []unstructured.Unstructured) bool {
	for _, backup := range items {
		moveData, _, _ := unstructured.NestedBool(backup.Object, "spec", "snapshotMoveData")
		if moveData && backup.GetLabels()["hypercdr.io/managed-by"] == "hypercdr" {
			return true
		}
	}
	return false
}

func (r *KubernetesClusterReader) readUploadCleanupInventory(ctx context.Context) map[string][]map[string]any {
	namespace := r.namespace
	if namespace == "" {
		namespace = "velero"
	}
	result := make(map[string][]map[string]any)
	uploads, err := r.dynamic.Resource(backupDataUploads).Namespace(namespace).List(ctx, metav1.ListOptions{LabelSelector: "hypercdr.io/managed-by=hypercdr"})
	if err != nil {
		return result
	}
	for _, upload := range uploads.Items {
		phase, _, _ := unstructured.NestedString(upload.Object, "status", "phase")
		annotations := upload.GetAnnotations()
		for _, owner := range upload.GetOwnerReferences() {
			if owner.Kind != "Backup" || owner.UID == "" || string(owner.UID) != upload.GetLabels()["velero.io/backup-uid"] {
				continue
			}
			state := annotations["hypercdr.io/temporary-cleanup-status"]
			detail := annotations["hypercdr.io/temporary-cleanup-detail"]
			switch phase {
			case "Completed", "Failed", "Canceled":
				if state == "" {
					state = "pending"
				}
			default:
				state = "waiting"
				detail = "Waiting for Velero to stop moving data."
			}
			result[string(owner.UID)] = append(result[string(owner.UID)], map[string]any{
				"upload": upload.GetName(), "status": state, "detail": detail,
			})
			break
		}
	}
	snapshots, err := r.dynamic.Resource(cleanupSnapshots).Namespace("").List(ctx, metav1.ListOptions{LabelSelector: "hypercdr.io/managed-by=hypercdr"})
	if err != nil && !apierrors.IsNotFound(err) {
		// An unavailable snapshot API cannot confirm that an upload is clean.
		for uid := range result {
			result[uid] = append(result[uid], map[string]any{
				"upload": "CSI snapshots", "status": "pending", "detail": "Waiting for the snapshot inventory.",
			})
		}
	} else if err == nil {
		for _, snapshot := range snapshots.Items {
			annotations := snapshot.GetAnnotations()
			uid := annotations["hypercdr.io/snapshot-backup-uid"]
			if uid == "" || annotations["hypercdr.io/snapshot-backup-namespace"] != namespace {
				continue
			}
			result[uid] = append(result[uid], map[string]any{
				"upload": snapshot.GetNamespace() + "/" + snapshot.GetName(),
				"status": "pending", "detail": "Waiting for the CSI snapshot to be reclaimed.",
			})
		}
	}
	return result
}

func aggregateUploadCleanup(uploads []map[string]any, backupPhase string) map[string]any {
	sort.Slice(uploads, func(i, j int) bool { return uploads[i]["upload"].(string) < uploads[j]["upload"].(string) })
	state := "completed"
	remaining := make([]map[string]any, 0, len(uploads))
	for _, upload := range uploads {
		switch upload["status"] {
		case "completed":
			continue
		case "failed":
			state = "failed"
		case "waiting":
			if state != "failed" {
				state = "waiting"
			}
		default:
			if state == "completed" {
				state = "pending"
			}
		}
		remaining = append(remaining, upload)
	}
	if state == "completed" && !snapshotCleanupTerminal(backupPhase) {
		state = "waiting"
	}
	return map[string]any{"status": state, "remaining": remaining}
}
