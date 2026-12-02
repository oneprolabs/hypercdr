package httpserver

import (
	"errors"
	"net/http"

	"hypercdr-platform/platform/backend/internal/store"
)

type clusterStorageValidationRequest struct {
	SourceOnly     bool     `json:"sourceOnly"`
	StorageClasses []string `json:"storageClasses"`
	DiscoverOnly   bool     `json:"discoverOnly"`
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
		tasks, err := r.store.ListTasks(clusterID)
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": "list_tasks_failed"})
			return
		}
		result := []store.Task{}
		for _, task := range tasks {
			if task.Type == "storage-validation" {
				result = append(result, task)
			}
		}
		writeJSON(w, 200, map[string]any{"tasks": result})
		return
	}
	var input clusterStorageValidationRequest
	if err := decodeJSON(req, &input); err != nil || len(input.StorageClasses) > 64 {
		writeJSON(w, 400, map[string]any{"error": "invalid_storage_validation_request"})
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
	task, err := r.store.CreateTask(store.TaskInput{TenantID: cluster.TenantID, ClusterID: clusterID, Type: "storage-validation", Status: "queued", CommandID: store.NewPublicID(), Payload: map[string]any{"sourceOnly": input.SourceOnly, "storageClasses": input.StorageClasses, "discoverOnly": input.DiscoverOnly, "requestedBy": requestActor(req)}})
	if errors.Is(err, store.ErrStorageValidationBusy) {
		writeJSON(w, 409, map[string]any{"error": "storage_validation_running"})
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": "create_storage_validation_failed"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
	r.startWorker(func() { r.dispatchComponentUpgrade(conn, task, "Storage validation dispatched to cluster agent") })
}
