package httpserver

import (
	"errors"
	"net/http"

	"hypercdr-platform/platform/backend/internal/store"
)

type takeoverConfirmationRequest struct {
	Step              string `json:"step"`
	Acknowledged      bool   `json:"acknowledged"`
	SourceIsolated    bool   `json:"sourceIsolated"`
	BusinessValidated bool   `json:"businessValidated"`
	TrafficSwitched   bool   `json:"trafficSwitched"`
}

type takeoverConfirmationResponse struct {
	Steps        []store.TakeoverStep       `json:"steps"`
	State        string                     `json:"state"`
	Confirmed    bool                       `json:"confirmed"`
	Confirmation store.TakeoverConfirmation `json:"confirmation"`
	CleanupTask  *store.Task                `json:"cleanupTask,omitempty"`
}

func (r *Router) takeoverConfirmation(w http.ResponseWriter, req *http.Request) {
	actor, authenticated := req.Context().Value(requestUserContextKey{}).(store.User)
	if !authenticated || actor.ID == "" || actor.TenantID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication_required"})
		return
	}
	task, found, err := r.store.GetTask(req.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "get_task_failed"})
		return
	}
	if !found || task.TenantID != actor.TenantID || task.Type != "takeover" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "takeover_not_found"})
		return
	}
	if req.Method == http.MethodGet {
		steps, err := r.store.GetTakeoverSteps(task.ID, actor.TenantID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "get_takeover_steps_failed"})
			return
		}
		confirmation, confirmed, err := r.store.GetTakeoverConfirmation(task.ID, actor.TenantID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "get_takeover_confirmation_failed"})
			return
		}
		state := "restoring"
		if task.Status == "succeeded" {
			state = "awaiting_confirmation"
		} else if !isActiveTaskStatus(task.Status) {
			state = "restore_failed"
		}
		if confirmed {
			state = "taken_over"
		}
		items, err := r.store.ListTasksFiltered(store.TaskFilter{TenantID: actor.TenantID, ClusterID: task.ClusterID, Types: []string{"protection-cleanup"}})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "get_retirement_failed"})
			return
		}
		var latest *store.Task
		for _, item := range items {
			if item.Payload["cleanupMode"] == "takeover" && item.Payload["recoveryTaskId"] == task.ID && (latest == nil || item.CreatedAt.After(latest.CreatedAt)) {
				copy := item
				latest = &copy
			}
		}
		if latest != nil {
			state = "retirement_failed"
			if isActiveTaskStatus(latest.Status) {
				state = "retiring"
			} else if latest.Status == "succeeded" {
				state = "retired"
			}
		}
		logins := make(map[string]string)
		loginFor := func(userID string) string {
			if userID == "" {
				return ""
			}
			if login, ok := logins[userID]; ok {
				return login
			}
			user, found, lookupErr := r.store.GetUser(userID)
			login := ""
			if lookupErr == nil && found && user.TenantID == actor.TenantID {
				login = user.Username
			}
			logins[userID] = login
			return login
		}
		for index := range steps {
			steps[index].ConfirmedLogin = loginFor(steps[index].ConfirmedBy)
		}
		confirmation.ConfirmedLogin = loginFor(confirmation.ConfirmedBy)
		writeJSON(w, http.StatusOK, takeoverConfirmationResponse{State: state, Confirmed: confirmed, Confirmation: confirmation, CleanupTask: latest, Steps: steps})
		return
	}
	if !hasBusinessPermission(actor, "recovery.execute") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission_denied"})
		return
	}
	var body takeoverConfirmationRequest
	if decodeJSON(req, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_takeover_confirmation"})
		return
	}
	if body.Step != "" {
		if !body.Acknowledged {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "takeover_acknowledgements_required"})
			return
		}
		step, err := r.store.ConfirmTakeoverStep(task.ID, actor.TenantID, actor.ID, body.Step)
		if errors.Is(err, store.ErrTakeoverNotConfirmable) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "takeover_step_not_ready", "message": "Restore must succeed, previous handover steps must be confirmed, and retirement must not have started."})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "confirm_takeover_step_failed"})
			return
		}
		writeJSON(w, http.StatusOK, step)
		return
	}
	if !body.SourceIsolated || !body.BusinessValidated || !body.TrafficSwitched {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "takeover_acknowledgements_required", "message": "Confirm source isolation, business validation, and external traffic switching before confirming takeover."})
		return
	}
	confirmation, err := r.store.ConfirmTakeover(task.ID, actor.TenantID, actor.ID)
	if errors.Is(err, store.ErrTakeoverNotConfirmable) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "takeover_not_ready"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "confirm_takeover_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": "taken_over", "confirmed": true, "confirmation": confirmation})
}
