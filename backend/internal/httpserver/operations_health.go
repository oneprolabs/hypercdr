package httpserver

import (
	"errors"
	"hypercdr-platform/platform/backend/internal/store"
	"net/http"
	"sort"
	"strings"
	"time"
)

type operationScope struct {
	TenantID string `json:"tenantId"`
	System   bool   `json:"system"`
}

// Only Operations endpoints support this explicit scope. Business-resource APIs
// retain their original ownership rules.
func (r *Router) operationsScope(req *http.Request, allowSystem bool) (operationScope, error) {
	u, ok := requestUser(req)
	if !ok || u.TenantID == "" {
		return operationScope{}, errors.New("authentication required")
	}
	tenant := strings.TrimSpace(req.URL.Query().Get("tenantId"))
	system := req.URL.Query().Get("scope") == "system"
	if system {
		if !allowSystem || !u.SystemAdmin || tenant != "" {
			return operationScope{}, errors.New("system scope requires a system administrator and no tenant selection")
		}
		return operationScope{System: true}, nil
	}
	if tenant == "" {
		tenant = u.TenantID
	}
	if tenant != u.TenantID {
		if !u.SystemAdmin {
			return operationScope{}, errors.New("organization scope forbidden")
		}
		tenants, err := r.store.ListTenants()
		if err != nil {
			return operationScope{}, err
		}
		found := false
		for _, t := range tenants {
			if t.ID == tenant {
				found = true
			}
		}
		if !found {
			return operationScope{}, errors.New("organization not found")
		}
	}
	return operationScope{TenantID: tenant}, nil
}
func (r *Router) operationsTenants(w http.ResponseWriter, req *http.Request) {
	u, ok := requestUser(req)
	if !ok || !u.SystemAdmin {
		writeJSON(w, 403, map[string]string{"error": "system_administrator_required"})
		return
	}
	tenants, err := r.store.ListTenants()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "organization_list_unavailable"})
		return
	}
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	items := []item{}
	for _, t := range tenants {
		items = append(items, item{t.ID, t.Name})
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (r *Router) recordOperationsAccess(req *http.Request, scope operationScope, action string) error {
	u, _ := requestUser(req)
	if !scope.System && scope.TenantID == u.TenantID {
		return nil
	}
	_, err := r.store.CreateAuditLog(store.AuditLogInput{ActorID: u.ID, Actor: u.Email, Action: action, ResourceType: "Operations Scope", ResourceName: scope.TenantID, Message: "Explicit Operations scope access", Payload: map[string]any{"scope": scope}})
	return err
}

type healthIssue struct {
	ID           string     `json:"id"`
	Severity     string     `json:"severity"`
	Title        string     `json:"title"`
	Resource     string     `json:"resource"`
	ResourceType string     `json:"resourceType"`
	ResourceID   string     `json:"resourceId"`
	TenantID     string     `json:"tenantId"`
	ClusterID    string     `json:"clusterId,omitempty"`
	TaskID       string     `json:"taskId,omitempty"`
	Message      string     `json:"message"`
	CheckedAt    *time.Time `json:"checkedAt"`
}
type healthResponse struct {
	Scope        operationScope `json:"scope"`
	CheckedAt    time.Time      `json:"checkedAt"`
	Issues       []healthIssue  `json:"issues"`
	RunningTasks int            `json:"runningTasks"`
	Status       string         `json:"status"`
	Notes        []string       `json:"notes"`
}

func buildOperationsHealth(scope operationScope, clusters []store.Cluster, repos []store.StorageRepository, tasks []store.Task, now time.Time) healthResponse {
	result := healthResponse{Scope: scope, CheckedAt: now, Issues: []healthIssue{}, Status: "healthy", Notes: []string{"Cluster freshness: 2 minutes. Storage validation freshness: 24 hours. Historical task failures are available in task history. Health is based on recorded Agent, storage and task observations; host capacity and infrastructure monitoring are not assessed here."}}
	add := func(i healthIssue) { result.Issues = append(result.Issues, i) }
	for _, c := range clusters {
		if !scope.System && c.TenantID != scope.TenantID {
			continue
		}
		i := healthIssue{ID: "cluster-" + c.ID, Resource: c.Name, ResourceType: "cluster", ResourceID: c.ID, ClusterID: c.ID, TenantID: c.TenantID}
		if !c.LastSeenAt.IsZero() {
			at := c.LastSeenAt
			i.CheckedAt = &at
		}
		switch {
		case c.ConnectionStatus == "offline":
			i.Severity = "critical"
			i.Title = "Agent offline"
			i.Message = "New operations cannot be dispatched. Check the cluster Agent connection."
		case c.LastSeenAt.IsZero() || now.Sub(c.LastSeenAt) > 2*time.Minute || c.LastSeenAt.After(now.Add(time.Minute)):
			i.Severity = "unknown"
			i.Title = "Cluster observation is stale"
			i.Message = "No recent Agent observation is available. Refresh or check connectivity."
		case c.Status != "healthy" && c.Status != "ready" && c.Status != "online":
			i.Severity = "warning"
			i.Title = "Cluster reports a degraded state"
			i.Message = "Reported state: " + c.Status
		default:
			continue
		}
		add(i)
	}
	for _, s := range repos {
		if !scope.System && s.TenantID != scope.TenantID {
			continue
		}
		i := healthIssue{ID: "storage-" + s.ID, Resource: s.Name, ResourceType: "storage", ResourceID: s.ID, TenantID: s.TenantID}
		if !s.LastValidatedAt.IsZero() {
			at := s.LastValidatedAt
			i.CheckedAt = &at
		}
		switch {
		case s.LastValidatedAt.IsZero() || now.Sub(s.LastValidatedAt) > 24*time.Hour || s.LastValidatedAt.After(now.Add(time.Minute)):
			i.Severity = "unknown"
			i.Title = "Storage validation is not current"
			i.Message = "Run a connection test from Object Storage to confirm availability."
		case s.Status != "connected" && s.Status != "ready" && s.Status != "available" && s.Status != "healthy":
			i.Severity = "critical"
			i.Title = "Storage connection failed"
			i.Message = "Latest validation state: " + s.Status
		default:
			continue
		}
		add(i)
	}
	// The latest cleanup for each original operation supersedes earlier attempts.
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].CreatedAt.After(tasks[j].CreatedAt) })
	cleanupKey := func(t store.Task) string {
		return t.TenantID + "/" + t.ClusterID + "/" + t.Type + "/" + t.ProtectionPlanID + "/" + operationsString(t.Payload, "cleanupMode") + "/" + operationsString(t.Payload, "namespace") + "/" + operationsString(t.Payload, "targetNamespace") + "/" + operationsString(t.Payload, "sourceNamespace") + "/" + operationsString(t.Payload, "originalTaskId") + "/" + operationsString(t.Payload, "drillTaskId")
	}
	failedCleanup := map[string]bool{}
	for _, t := range tasks {
		if t.Status == "failed" {
			failedCleanup[cleanupKey(t)] = true
		}
	}
	seen := map[string]bool{}
	for _, t := range tasks {
		if !scope.System && t.TenantID != scope.TenantID {
			continue
		}
		active := t.Status == "queued" || t.Status == "running" || t.Status == "dispatched" || t.Status == "accepted" || t.Status == "finalizing" || t.Status == "canceling"
		if active {
			result.RunningTasks++
		}
		cleanup := t.Type == "protection-cleanup" || t.Type == "cache-cleanup" || t.Type == "drill-cleanup"
		if cleanup {
			key := cleanupKey(t)
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		recovering := cleanup && active && failedCleanup[cleanupKey(t)]
		if !(cleanup && t.Status == "failed") && !recovering && !(active && (t.ErrorCode == "ABORT_NOT_CONFIRMED" || t.ErrorCode == "CANCEL_NOT_CONFIRMED")) {
			continue
		}
		at := t.CompletedAt
		if at.IsZero() {
			at = t.CreatedAt
		}
		if recovering {
			add(healthIssue{ID: "task-" + t.ID, Severity: "warning", Title: "Cleanup recovery in progress", Resource: t.Type, ResourceType: "task", ResourceID: t.ID, TaskID: t.ID, ClusterID: t.ClusterID, TenantID: t.TenantID, Message: "A retry is running. Recovery is not confirmed until cleanup succeeds.", CheckedAt: &at})
			continue
		}
		add(healthIssue{ID: "task-" + t.ID, Severity: "warning", Title: "Operation needs attention", Resource: t.Type, ResourceType: "task", ResourceID: t.ID, TaskID: t.ID, ClusterID: t.ClusterID, TenantID: t.TenantID, Message: redactSensitive(t.ErrorMessage), CheckedAt: &at})
	}
	for _, i := range result.Issues {
		if i.Severity == "critical" {
			result.Status = "degraded"
			break
		}
		if i.Severity == "warning" {
			result.Status = "degraded"
		} else if result.Status == "healthy" {
			result.Status = "unknown"
		}
	}
	return result
}
func (r *Router) operationsHealth(w http.ResponseWriter, req *http.Request) {
	u, _ := requestUser(req)
	if !hasBusinessPermission(u, "resources.view") {
		writeJSON(w, 403, map[string]string{"error": "organization_permission_required"})
		return
	}
	scope, err := r.operationsScope(req, true)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "operations_scope_forbidden", "message": err.Error()})
		return
	}
	if err = r.recordOperationsAccess(req, scope, "View Operations Health"); err != nil {
		writeJSON(w, 503, map[string]string{"error": "scope_audit_unavailable"})
		return
	}
	clusters, err := r.store.ListClusters()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "health_check_unavailable"})
		return
	}
	repos, err := r.store.ListStorageRepositories()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "health_check_unavailable"})
		return
	}
	tasks, err := r.store.ListTasks("")
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "health_check_unavailable"})
		return
	}
	writeJSON(w, 200, buildOperationsHealth(scope, clusters, repos, tasks, time.Now().UTC()))
}

func operationsString(values map[string]any, key string) string {
	s, _ := values[key].(string)
	return s
}

func (r *Router) authorizeOperationsCluster(w http.ResponseWriter, req *http.Request) bool {
	user, ok := requestUser(req)
	if !ok || !canReadAdministrativeLogs(user) {
		writeJSON(w, 403, map[string]string{"error": "administrator_required"})
		return false
	}
	scope, err := r.operationsScope(req, false)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "operations_scope_forbidden"})
		return false
	}
	clusters, err := r.store.ListClusters()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "cluster_check_unavailable"})
		return false
	}
	for _, c := range clusters {
		if c.ID == req.PathValue("id") && c.TenantID == scope.TenantID {
			if err = r.recordOperationsAccess(req, scope, "Collect Cluster Diagnostics"); err != nil {
				writeJSON(w, 503, map[string]string{"error": "scope_audit_unavailable"})
				return false
			}
			return true
		}
	}
	writeJSON(w, 404, map[string]string{"error": "cluster_not_found"})
	return false
}
