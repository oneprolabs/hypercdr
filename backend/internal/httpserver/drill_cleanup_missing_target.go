package httpserver

import (
	"fmt"
	"hypercdr-platform/platform/backend/internal/store"
	"net/http"
	"slices"
)

const drillCleanupTargetMissingWarning = "The original target cluster is no longer registered. Cleanup completed with a warning: resource deletion was skipped, and any resources remaining on the original cluster could not be verified."

func (r *Router) drillCleanupTargetMissing(task store.Task) (bool, error) {
	if task.ClusterID == "" {
		return true, nil
	}
	clusters, err := r.store.ListClusters()
	if err != nil {
		return false, err
	}
	for _, cluster := range clusters {
		if cluster.ID == task.ClusterID && cluster.TenantID == task.TenantID {
			return false, nil
		}
	}
	return true, nil
}

func (r *Router) completeMissingDrillCleanup(task store.Task) (store.Task, error) {
	updated, _, err := r.store.UpdateTaskStatus(store.TaskStatusInput{
		TaskID: task.ID, Status: "succeeded", Progress: 100, MarkDone: true,
		ErrorCode: "CLEANUP_TARGET_CLUSTER_MISSING", ErrorMessage: drillCleanupTargetMissingWarning,
		Payload: map[string]any{"cleanupSkipped": true, "cleanupWarning": drillCleanupTargetMissingWarning},
	})
	if err != nil {
		return task, err
	}
	if err := r.addTaskEventIfChanged(store.TaskEventInput{TaskID: task.ID, Level: "warning", Reason: "cleanup_skipped_target_missing", Message: drillCleanupTargetMissingWarning}); err != nil {
		r.logger.Warn("failed to record skipped drill cleanup warning", "task_id", task.ID, "error", err)
	}
	return updated, nil
}

// There is no remote deletion in this branch. Never substitute the plan's new
// target or a cluster with the same name for an archived recovery's identity.
func (r *Router) skippedMissingDrillCleanup(w http.ResponseWriter, drill store.Task, namespaces []string) {
	tasks, err := r.store.ListTasks("")
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "list_tasks_failed"})
		return
	}
	for _, task := range tasks {
		existing := uniqueNonEmptyStrings(stringSlicePayload(task.Payload, "drillNamespaces"))
		slices.Sort(existing)
		if task.TenantID != drill.TenantID || task.Type != "protection-cleanup" || stringPayload(task.Payload, "cleanupMode") != "drill" || stringPayload(task.Payload, "drillTaskId") != drill.ID || !slices.Equal(existing, namespaces) {
			continue
		}
		if task.Status == "succeeded" || isActiveTaskStatus(task.Status) {
			if task.Status != "succeeded" {
				task, err = r.completeMissingDrillCleanup(task)
			}
			if err != nil {
				writeJSON(w, 500, map[string]any{"error": "complete_drill_cleanup_failed"})
				return
			}
			writeJSON(w, 200, map[string]any{"task": task, "warning": drillCleanupTargetMissingWarning, "reused": true})
			return
		}
	}
	cleanup, err := r.store.CreateTask(store.TaskInput{TenantID: drill.TenantID, ProtectionPlanID: drill.ProtectionPlanID, Type: "protection-cleanup", Status: "queued", CommandID: store.NewPublicID(), Payload: map[string]any{
		"cleanupMode": "drill", "drillTaskId": drill.ID, "recoveryTaskId": drill.ID, "drillNamespaces": namespaces, "cleanupSkipped": true,
	}})
	if err == nil {
		cleanup, err = r.completeMissingDrillCleanup(cleanup)
	}
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": "complete_drill_cleanup_failed", "message": fmt.Sprint(err)})
		return
	}
	writeJSON(w, 200, map[string]any{"task": cleanup, "warning": drillCleanupTargetMissingWarning})
}
