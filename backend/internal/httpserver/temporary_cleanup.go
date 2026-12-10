package httpserver

import (
	"net/http"
	"time"

	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

func (r *Router) retryTemporaryCleanup(w http.ResponseWriter, req *http.Request) {
	task, found, err := r.findTaskByID("", req.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_task_failed"})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task_not_found"})
		return
	}
	backupName := taskPayloadString(task.Payload, "veleroBackupName")
	state := stringFromMap(mapFromAny(task.Payload["temporaryCleanup"]), "status")
	if task.Type != "backup" || task.CompletedAt.IsZero() || backupName == "" || state == "" || state == "completed" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "cleanup_not_retryable", "message": "This task has no outstanding temporary resource cleanup."})
		return
	}
	conn, online := r.hub.get(task.ClusterID)
	if !online {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "agent_offline", "message": "The cluster agent is offline. Retry when it reconnects."})
		return
	}
	message := protocol.Message[protocol.InventoryRequestPayload]{
		Version: protocol.Version, MessageID: store.NewPublicID(), MessageKind: protocol.MessageKindRequest,
		Type: protocol.MessagePlatformInventoryRequest, ClusterID: task.ClusterID, Timestamp: time.Now().UTC(),
		Payload: protocol.InventoryRequestPayload{
			RequestID: store.NewPublicID(), Scope: "backup-temporary-cleanup", BackupTaskID: task.ID, VeleroBackupName: backupName,
		},
	}
	if err := r.writeAgentMessage(conn, message); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "cleanup_request_failed"})
		return
	}
	writeJSON(w, http.StatusAccepted, cleanupRetryResponse{Status: "submitted"})
}
