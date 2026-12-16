package httpserver

import (
	"errors"
	"regexp"

	"hypercdr-platform/platform/backend/internal/protocol"
	"net/http"

	"hypercdr-platform/platform/backend/internal/store"
)

type clusterStorageValidationRequest struct {
	ClearTaskID    string                             `json:"clearTaskId"`
	SaveTaskID     string                             `json:"saveTaskId"`
	Selection      *protocol.SnapshotStorageSelection `json:"selection"`
	SourceOnly     bool                               `json:"sourceOnly"`
	StorageClasses []string                           `json:"storageClasses"`
	DiscoverOnly   bool                               `json:"discoverOnly"`
}

var snapshotStorageName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

func validSnapshotStorageSelection(input clusterStorageValidationRequest) bool {
	selection := input.Selection
	if selection == nil {
		return true
	}
	if name := selection.DeleteStorageClass; name != "" && (selection.NewTemporaryClass != "" || selection.TemplateStorageClass != "" || selection.ExistingTemporaryClass != "" || selection.TemporaryParameters != nil || selection.SnapshotClass != "" || len(name) > 253 || !snapshotStorageName.MatchString(name)) {
		return false
	}
	if name := selection.TemplateStorageClass; name != "" && (selection.NewTemporaryClass == "" || len(name) > 253 || !snapshotStorageName.MatchString(name)) {
		return false
	}
	if name := selection.NewTemporaryClass; name != "" && (selection.ExistingTemporaryClass != "" || selection.TemporaryParameters == nil || len(name) > 253 || !snapshotStorageName.MatchString(name) || (len(input.StorageClasses) == 1 && name == input.StorageClasses[0])) {
		return false
	}
	if name := selection.ExistingTemporaryClass; name != "" && (selection.TemporaryParameters != nil || len(name) > 253 || !snapshotStorageName.MatchString(name)) {
		return false
	}
	if selection.TemporaryParameters != nil {
		if len(*selection.TemporaryParameters) > 128 {
			return false
		}
		n := 0
		for key, value := range *selection.TemporaryParameters {
			if key == "" {
				return false
			}
			n += len(key) + len(value)
		}
		if n > 32*1024 {
			return false
		}
	}
	return input.SourceOnly && !input.DiscoverOnly && len(input.StorageClasses) == 1 &&
		len(selection.Namespace) <= 63 && snapshotStorageName.MatchString(selection.Namespace) &&
		len(selection.PVC) <= 253 && snapshotStorageName.MatchString(selection.PVC) &&
		len(selection.SnapshotClass) <= 253 && (selection.SnapshotClass == "" || snapshotStorageName.MatchString(selection.SnapshotClass))
}

type clusterStorageValidationResponse struct {
	Tasks []store.Task `json:"tasks"`
}
type clusterStorageValidationQueuedResponse struct {
	Task store.Task `json:"task"`
}

func (r *Router) clusterStorageValidation(w http.ResponseWriter, req *http.Request) {
	clusterID := req.PathValue("id")
	clusters, err := r.store.ListClusters()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": "list_clusters_failed"})
		return
	}
	var cluster *store.Cluster
	for index := range clusters {
		if clusters[index].ID == clusterID && tenantVisible(req, clusters[index].TenantID) {
			cluster = &clusters[index]
			break
		}
	}
	if cluster == nil {
		writeJSON(w, 404, map[string]any{"error": "cluster_not_found"})
		return
	}
	if req.Method == http.MethodGet {
		if taskID := req.URL.Query().Get("resetTaskId"); taskID != "" {
			if err := r.resetSnapshotStorage(req.Context(), *cluster, taskID, true); err != nil {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "snapshot_storage_reset_blocked", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "can_reset"})
			return
		}
		if namespace := req.URL.Query().Get("snapshotNamespace"); namespace != "" {
			if len(namespace) > 63 || !snapshotStorageName.MatchString(namespace) {
				writeJSON(w, 400, map[string]any{"error": "invalid_namespace"})
				return
			}
			volumes, err := r.currentSnapshotVolumes(req.Context(), cluster.ID, []string{namespace})
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "snapshot_storage_inventory_failed", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"volumes": volumes})
			return
		}
		tasks, err := r.store.ListTasksFiltered(store.TaskFilter{TenantID: cluster.TenantID, ClusterID: clusterID, Types: []string{"storage-validation"}})
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": "list_tasks_failed"})
			return
		}
		if tasks == nil {
			tasks = []store.Task{}
		}
		writeJSON(w, 200, clusterStorageValidationResponse{Tasks: tasks})
		return
	}
	var input clusterStorageValidationRequest
	if err := decodeJSON(req, &input); err != nil || len(input.StorageClasses) > 64 || !validSnapshotStorageSelection(input) {
		writeJSON(w, 400, map[string]any{"error": "invalid_storage_validation_request"})
		return
	}
	if input.ClearTaskID != "" {
		if input.SaveTaskID != "" || input.Selection != nil || input.SourceOnly || input.DiscoverOnly || len(input.StorageClasses) != 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_storage_validation_request"})
			return
		}
		if err := r.resetSnapshotStorage(req.Context(), *cluster, input.ClearTaskID, false); err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "snapshot_storage_clear_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "cleared"})
		return
	}
	if input.SaveTaskID != "" {
		if err := r.saveSnapshotStorage(req.Context(), *cluster, input.SaveTaskID); err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "snapshot_storage_save_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
		return
	}
	for _, name := range input.StorageClasses {
		if name == "" || len(name) > 253 {
			writeJSON(w, 400, map[string]any{"error": "invalid_storage_class"})
			return
		}
	}
	if input.SourceOnly && !input.DiscoverOnly && len(input.StorageClasses) == 0 {
		writeJSON(w, 400, map[string]any{"error": "select_source_storage_classes"})
		return
	}
	conn, online := r.hub.get(clusterID)
	if !online {
		writeJSON(w, 409, map[string]any{"error": "agent_offline"})
		return
	}
	if input.SourceOnly && !r.hub.supportsSourceStorageValidation(clusterID) {
		writeJSON(w, 409, map[string]any{"error": "Upgrade the communication Agent to test business storage classes independently"})
		return
	}
	if input.Selection != nil && !r.hub.supportsSnapshotStorageSelection(clusterID, conn) {
		writeJSON(w, 409, map[string]any{"error": "snapshot_storage_agent_upgrade_required", "message": "Upgrade the communication Agent to select a snapshot class using a bound PVC."})
		return
	}
	if input.Selection != nil && ((input.Selection.ExistingTemporaryClass != "" && !r.hub.supportsSnapshotExistingStorage(clusterID, conn)) ||
		(input.Selection.NewTemporaryClass != "" && !r.hub.supportsSnapshotNamedStorage(clusterID, conn)) ||
		((input.Selection.TemplateStorageClass != "" || input.Selection.DeleteStorageClass != "") && !r.hub.supportsSnapshotStorageTemplate(clusterID, conn))) {
		writeJSON(w, 409, map[string]any{"error": "snapshot_storage_agent_upgrade_required", "message": "Upgrade the cluster Agent to create or select a backup StorageClass."})
		return
	}
	payload := map[string]any{"sourceOnly": input.SourceOnly, "storageClasses": input.StorageClasses, "discoverOnly": input.DiscoverOnly, "requestedBy": requestActor(req)}
	if selection := input.Selection; selection != nil {
		fields := map[string]any{"namespace": selection.Namespace, "pvc": selection.PVC, "snapshotClass": selection.SnapshotClass}
		if selection.DeleteStorageClass != "" {
			fields["deleteStorageClass"] = selection.DeleteStorageClass
		}
		if selection.NewTemporaryClass != "" {
			fields["newTemporaryClass"] = selection.NewTemporaryClass
			if selection.TemplateStorageClass != "" {
				fields["templateStorageClass"] = selection.TemplateStorageClass
			}
		}
		if selection.ExistingTemporaryClass != "" {
			fields["existingTemporaryClass"] = selection.ExistingTemporaryClass
		}
		if selection.TemporaryParameters != nil {
			fields["temporaryParameters"] = *selection.TemporaryParameters
		}
		payload["selection"] = fields
	}
	task, err := r.store.CreateTask(store.TaskInput{TenantID: cluster.TenantID, ClusterID: clusterID, Type: "storage-validation", Status: "queued", CommandID: store.NewPublicID(), Payload: payload})
	if errors.Is(err, store.ErrStorageValidationBusy) {
		writeJSON(w, 409, map[string]any{"error": "storage_validation_running"})
		return
	}
	if errors.Is(err, store.ErrBackupStorageClassReferenced) {
		writeJSON(w, 409, map[string]any{"error": "backup_storage_class_referenced", "message": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": "create_storage_validation_failed"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
	r.startWorker(func() { r.dispatchComponentUpgrade(conn, task, "Storage validation dispatched to cluster agent") })
}
