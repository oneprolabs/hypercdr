package httpserver

import (
	"net/http"
	"strings"
	"time"

	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

func (r *Router) skipTaskReadiness(w http.ResponseWriter, req *http.Request) {
	taskID := req.PathValue("id")
	task, found, err := r.store.GetTask(taskID)
	if err != nil || !found || !tenantVisible(req, task.TenantID) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task_not_found"})
		return
	}
	if task.Type != "drill" || !isActiveTaskStatus(task.Status) || !strings.EqualFold(stringPayload(task.Payload, "readinessStage"), "started") {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "readiness_wait_not_active", "message": "The Drill is not waiting for workload readiness."})
		return
	}
	payload := map[string]any{}
	for key, value := range task.Payload {
		payload[key] = value
	}
	payload["skipWaitForWorkloadReady"] = true
	if _, _, err = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: task.ID, Payload: payload}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_task_failed"})
		return
	}
	r.hub.mu.RLock()
	conn := r.hub.sessions[task.ClusterID]
	r.hub.mu.RUnlock()
	if conn == nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "agent_offline"})
		return
	}
	message := protocol.Message[protocol.ReadinessControlPayload]{Version: protocol.Version, MessageID: store.NewPublicID(), MessageKind: protocol.MessageKindRequest, Type: protocol.MessagePlatformReadinessControl, ClusterID: task.ClusterID, Timestamp: time.Now().UTC(), Payload: protocol.ReadinessControlPayload{TaskID: task.ID, CommandID: task.CommandID, SkipWaitForWorkloadReady: true}}
	if err := r.writeAgentMessage(conn, message); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "agent_control_failed"})
		return
	}
	_ = r.store.AddTaskEvent(store.TaskEventInput{TaskID: task.ID, Level: "info", Reason: "workload_readiness_skipped", Message: "Workload readiness wait skipped by user.", Payload: map[string]any{"skipWaitForWorkloadReady": true}})
	writeJSON(w, http.StatusOK, skipReadinessResponse{TaskID: task.ID, SkipWaitForWorkloadReady: true})
}
