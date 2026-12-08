package httpserver

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"hypercdr-platform/platform/backend/internal/store"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type auditResponseWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *auditResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *auditResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.body.Len() < 64*1024 {
		remaining := 64*1024 - w.body.Len()
		if len(body) < remaining {
			remaining = len(body)
		}
		_, _ = w.body.Write(body[:remaining])
	}
	return w.ResponseWriter.Write(body)
}

func (r *Router) withAuditLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, authenticated := requestUser(req)
		if !authenticated || !isAuditedMutation(req) {
			next.ServeHTTP(w, req)
			return
		}
		action, resourceType, pathResourceID, recognized := auditOperation(req)
		if !recognized {
			next.ServeHTTP(w, req)
			return
		}
		recorder := &auditResponseWriter{ResponseWriter: w}
		next.ServeHTTP(recorder, req)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		response := map[string]any{}
		_ = json.Unmarshal(recorder.body.Bytes(), &response)
		resourceID := auditResponseString(response, "id")
		if resourceID == "" {
			resourceID = pathResourceID
		}
		resourceName := auditResponseString(response, "name")
		if resourceName == "" {
			resourceName = auditResponseString(response, "displayName")
		}
		if resourceName == "" {
			resourceName = auditResponseString(response, "email")
		}
		if payload, ok := response["payload"].(map[string]any); ok && resourceName == "" {
			resourceName = auditResponseString(payload, "sourceNamespace")
		}
		result := "Success"
		message := auditResponseString(response, "message")
		if status >= http.StatusBadRequest {
			result = "Failed"
			if message == "" {
				message = auditResponseString(response, "error")
			}
		}
		sink := r.auditSink
		if sink == nil {
			sink = storeAuditSink{store: r.store}
		}
		targetOrganization := user.TenantID
		err := sink.RecordAudit(req.Context(), EditionAuditEvent{TenantID: targetOrganization, ActorID: user.ID, Actor: requestActor(req), Action: action, ResourceType: resourceType, ResourceID: validAuditUUID(resourceID), ResourceName: resourceName, Result: result, Message: message, HTTPStatus: status})
		if err != nil {
			r.logger.Error("write audit log failed", "error", err, "action", action, "actor", requestActor(req))
		}
	})
}

func isAuditedMutation(req *http.Request) bool {
	if req.Method != http.MethodPost && req.Method != http.MethodPatch && req.Method != http.MethodPut && req.Method != http.MethodDelete {
		return false
	}
	path := req.URL.Path
	return path != "/api/v1/auth/login" && !strings.HasPrefix(path, "/api/v1/agent-tokens") && !strings.HasPrefix(path, "/api/v1/audit-logs")
}

func auditOperation(req *http.Request) (string, string, string, bool) {
	path := req.URL.Path
	parts := strings.Split(strings.Trim(path, "/"), "/")
	resourceType, resourceID := "Platform", ""
	if len(parts) >= 3 {
		resourceType = strings.ReplaceAll(parts[2], "-", " ")
	}
	if len(parts) >= 4 {
		resourceID = parts[3]
	}
	action := map[string]string{
		"POST /api/v1/tasks/takeover-confirmation": "Confirm Takeover",
		"POST /api/v1/tasks/retire-takeover":       "Retire Takeover Environment",
		"POST /api/v1/auth/logout":                 "Sign Out", "PATCH /api/v1/auth/me": "Update Profile", "PATCH /api/v1/auth/me/theme": "Update Appearance", "POST /api/v1/auth/change-password": "Change Password",
		"POST /api/v1/users": "Create User", "PATCH /api/v1/users": "Update User", "DELETE /api/v1/users": "Delete User", "POST /api/v1/users/password": "Reset User Password",
		"PATCH /api/v1/clusters": "Update Cluster", "DELETE /api/v1/clusters": "Delete Cluster", "POST /api/v1/clusters/default": "Set Default Cluster", "POST /api/v1/clusters/force-cleanup": "Force Clean Cluster", "POST /api/v1/clusters/unregister": "Unregister Cluster", "POST /api/v1/clusters/agent/upgrade": "Upgrade Comm Agent", "POST /api/v1/clusters/velero/upgrade": "Upgrade Velero Agent", "POST /api/v1/clusters/inventory/request": "Refresh Cluster Inventory",
		"PATCH /api/v1/applications": "Update Application", "PUT /api/v1/applications/tags": "Update Application Tags",
		"POST /api/v1/tags": "Create Tag", "PATCH /api/v1/tags": "Update Tag", "DELETE /api/v1/tags": "Delete Tag",
		"POST /api/v1/storage-repositories": "Create Storage", "PATCH /api/v1/storage-repositories": "Update Storage", "DELETE /api/v1/storage-repositories": "Delete Storage", "POST /api/v1/storage-repositories/test": "Test Storage Connection", "POST /api/v1/storage-repositories/sync": "Sync Storage",
		"POST /api/v1/policies": "Create Policy", "PATCH /api/v1/policies": "Update Policy", "DELETE /api/v1/policies": "Delete Policy",
		"POST /api/v1/protection-plans": "Create DR Configuration", "POST /api/v1/protection-plans/storage/reconfigure": "Reconfigure DR Storage", "DELETE /api/v1/protection-plans": "Delete DR Configuration",
		"POST /api/v1/restore-points/delete": "Delete Restore Point", "POST /api/v1/tasks/cancel": "Cancel Task", "POST /api/v1/tasks/backup": "Start Sync", "POST /api/v1/tasks/restore": "Start Restore", "POST /api/v1/tasks/drill": "Start Drill", "POST /api/v1/tasks/takeover": "Start Takeover",
		"POST /api/v1/platform/releases": "Register HyperCDR Release", "POST /api/v1/platform/upgrades": "Start Platform Upgrade",
	}
	normalized := make([]string, 0, len(parts))
	for _, segment := range parts {
		if validAuditUUID(segment) == "" {
			normalized = append(normalized, segment)
		}
	}
	lookup := req.Method + " /" + strings.Join(normalized, "/")
	if value := action[lookup]; value != "" {
		return value, strings.Title(resourceType), resourceID, true
	}
	return "", "", "", false
}

func auditResponseString(values map[string]any, key string) string {
	if value, ok := values[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func validAuditUUID(value string) string {
	value = strings.TrimSpace(value)
	if len(value) == 36 && strings.Count(value, "-") == 4 {
		return value
	}
	return ""
}

func tenantManagementAuditActions() []string {
	return []string{"Change Password", "Create User", "Update User", "Delete User", "Reset User Password", "Sign Out", "Update Profile", "Update Appearance", "Update Organization", "Update Role", "Create Role", "Delete Role", "Update Billing Configuration"}
}
func (r *Router) auditFilter(req *http.Request) (store.AuditLogFilter, error) {
	u, ok := requestUser(req)
	if !ok || u.TenantID == "" {
		return store.AuditLogFilter{}, errors.New("authentication required")
	}
	if !canReadAdministrativeLogs(u) && !hasBusinessPermission(u, "resources.view") {
		return store.AuditLogFilter{}, errors.New("resource visibility required")
	}
	scope, err := r.operationsScope(req, true)
	if err != nil {
		return store.AuditLogFilter{}, err
	}
	f := store.AuditLogFilter{TenantID: scope.TenantID, Query: strings.TrimSpace(req.URL.Query().Get("q")), Result: req.URL.Query().Get("result"), Action: req.URL.Query().Get("action")}
	category := req.URL.Query().Get("category")
	if scope.System {
		if category != "" && category != "platform" {
			return f, errors.New("platform scope only exposes platform management records")
		}
		category = "platform"
	}
	if category != "" && category != "business" && category != "tenant" && category != "platform" {
		return f, errors.New("invalid audit category")
	}
	if !canReadAdministrativeLogs(u) {
		if category != "" && category != "business" {
			return f, errors.New("audit category forbidden")
		}
		f.Actions = businessAuditActions()
	} else if !u.SystemAdmin {
		if category == "platform" {
			return f, errors.New("platform audit requires system administrator")
		}
		f.Actions = append(businessAuditActions(), tenantManagementAuditActions()...)
	}
	if category == "business" {
		f.Actions = businessAuditActions()
	}
	if category == "tenant" {
		f.Actions = tenantManagementAuditActions()
	}
	// Platform category is an explicit allowlist, never a catch-all for future types.
	if category == "platform" {
		f.Actions = []string{"Register HyperCDR Release", "Start Platform Upgrade", "View Operations Health", "Read Diagnostic Logs", "Read Operation Records", "Generate Support Bundle", "Download Support Bundle", "Delete Support Bundle", "List Support Bundles", "Collect Cluster Diagnostics"}
	}
	f.Limit, _ = strconv.Atoi(req.URL.Query().Get("limit"))
	if f.Limit < 1 || f.Limit > 500 {
		f.Limit = 50
	}
	f.Offset, _ = strconv.Atoi(req.URL.Query().Get("offset"))
	if f.Offset < 0 {
		f.Offset = 0
	}
	for key, dest := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if value := req.URL.Query().Get(key); value != "" {
			parsed, e := time.Parse(time.RFC3339, value)
			if e != nil {
				return f, fmt.Errorf("invalid %s time", key)
			}
			*dest = parsed
		}
	}
	if !f.From.IsZero() && !f.To.IsZero() && f.From.After(f.To) {
		return f, errors.New("invalid time range")
	}
	if err = r.recordOperationsAccess(req, scope, "Read Operation Records"); err != nil {
		return f, err
	}
	return f, nil
}
func presentAudit(items []store.AuditLog, user store.User) []store.AuditLog {
	business := map[string]bool{}
	for _, a := range businessAuditActions() {
		business[a] = true
	}
	tenant := map[string]bool{}
	for _, a := range tenantManagementAuditActions() {
		tenant[a] = true
	}
	for i := range items {
		item := &items[i]
		item.Category = "platform"
		if business[item.Action] {
			item.Category = "business"
		} else if tenant[item.Action] {
			item.Category = "tenant"
		}
		item.Message = redactSensitive(item.Message)
		item.ResourceName = redactSensitive(item.ResourceName)
		if item.Payload != nil {
			if raw, err := json.Marshal(item.Payload); err == nil {
				var sanitized map[string]any
				if json.Unmarshal([]byte(redactSensitive(string(raw))), &sanitized) == nil {
					item.Payload = sanitized
				} else {
					item.Payload = nil
				}
			} else {
				item.Payload = nil
			}
		}
		if item.Result == "Success" && (item.Action == "Start Sync" || item.Action == "Start Drill" || item.Action == "Start Restore" || item.Action == "Start Takeover") {
			item.Result = "Submitted"
			item.TaskID = item.ResourceID
		}
		if !user.SystemAdmin {
			item.Payload = nil
		}
	}
	return nonNilSlice(items)
}
func (r *Router) listAuditLogs(w http.ResponseWriter, req *http.Request) {
	f, err := r.auditFilter(req)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "audit_scope_forbidden", "message": err.Error()})
		return
	}
	limit := f.Limit
	f.Limit++
	items, err := r.store.QueryAuditLogs(f)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "list_audit_logs_failed"})
		return
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	u, _ := requestUser(req)
	writeJSON(w, 200, map[string]any{"items": presentAudit(items, u), "hasMore": more, "limit": limit, "offset": f.Offset})
}
func (r *Router) exportAuditLogs(w http.ResponseWriter, req *http.Request) {
	f, err := r.auditFilter(req)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "audit_scope_forbidden"})
		return
	}
	f.Offset = 0
	f.Limit = 500
	if f.To.IsZero() {
		f.To = time.Now().UTC()
	}
	// Validate storage access before sending the download headers.
	items, err := r.store.QueryAuditLogs(f)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "export_audit_logs_failed"})
		return
	}
	u, _ := requestUser(req)
	location := time.UTC
	if tz := req.URL.Query().Get("timezone"); tz != "" {
		if l, e := time.LoadLocation(tz); e == nil {
			location = l
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="hypercdr-activity.csv"`)
	writer := csv.NewWriter(w)
	_ = writer.Write([]string{"Time", "User", "Category", "Operation", "Resource", "Result", "Task ID"})
	for {
		for _, item := range presentAudit(items, u) {
			values := []string{item.CreatedAt.In(location).Format(time.RFC3339), item.Actor, item.Category, item.Action, item.ResourceName, item.Result, item.TaskID}
			for i, v := range values {
				if strings.HasPrefix(v, "=") || strings.HasPrefix(v, "+") || strings.HasPrefix(v, "-") || strings.HasPrefix(v, "@") {
					values[i] = "'" + v
				}
			}
			if writer.Write(values) != nil {
				return
			}
		}
		writer.Flush()
		if writer.Error() != nil || len(items) < f.Limit {
			return
		}
		if req.Context().Err() != nil {
			return
		}
		f.Offset += len(items)
		items, err = r.store.QueryAuditLogs(f)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

// Fail closed for unknown/new audit categories. An administrator's business
// actions remain visible; identity, billing and platform management do not.
func businessAuditActions() []string {
	return []string{
		"Update Cluster", "Delete Cluster", "Set Default Cluster", "Force Clean Cluster", "Unregister Cluster",
		"Upgrade Comm Agent", "Upgrade Velero Agent", "Refresh Cluster Inventory",
		"Update Application", "Update Application Tags", "Create Tag", "Update Tag", "Delete Tag",
		"Create Storage", "Update Storage", "Delete Storage", "Test Storage Connection", "Sync Storage",
		"Create Policy", "Update Policy", "Delete Policy", "Create DR Configuration", "Reconfigure DR Storage", "Delete DR Configuration",
		"Delete Restore Point", "Cancel Task", "Start Sync", "Start Restore", "Start Drill", "Start Takeover",
		"Confirm Takeover", "Retire Takeover Environment",
	}
}

func canReadAdministrativeLogs(user store.User) bool {
	return user.SystemAdmin || user.Role == "admin"
}
