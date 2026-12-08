package httpserver

import (
	"encoding/json"
	"errors"
	"hypercdr-platform/platform/backend/internal/store"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type bundleMetadata struct {
	supportBundleResponse
	TenantID  string    `json:"tenantId"`
	Scope     string    `json:"scope"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func readBundleMetadata(name string) (bundleMetadata, error) {
	var m bundleMetadata
	b, e := os.ReadFile(filepath.Join(supportBundleDir(), name+".json"))
	if e != nil {
		return m, e
	}
	e = json.Unmarshal(b, &m)
	return m, e
}
func (r *Router) authorizeBundle(req *http.Request, name string) bool {
	u, ok := requestUser(req)
	if !ok || !canReadAdministrativeLogs(u) {
		return false
	}
	m, e := readBundleMetadata(name)
	if e != nil {
		return os.IsNotExist(e) && u.SystemAdmin
	} // Existing platform-only archives remain system-only.
	if time.Now().After(m.ExpiresAt) {
		return false
	}
	return u.SystemAdmin || (m.Scope == "tenant" && m.TenantID == u.TenantID)
}
func (r *Router) bundleAudit(req *http.Request, action, name string) error {
	u, ok := requestUser(req)
	if !ok {
		return errors.New("authentication required")
	}
	m, _ := readBundleMetadata(name)
	_, e := r.store.CreateAuditLog(store.AuditLogInput{ActorID: u.ID, Actor: u.Email, Action: action, ResourceType: "Support Bundle", ResourceName: name, Result: "Success", Payload: map[string]any{"targetTenantId": m.TenantID, "scope": m.Scope}})
	return e
}
func (r *Router) listSupportBundles(w http.ResponseWriter, req *http.Request) {
	u, ok := requestUser(req)
	if !ok || !canReadAdministrativeLogs(u) {
		writeJSON(w, 403, map[string]string{"error": "administrator_required"})
		return
	}
	scope, e := r.operationsScope(req, true)
	if e != nil {
		writeJSON(w, 403, map[string]string{"error": "operations_scope_forbidden"})
		return
	}
	entries, e := os.ReadDir(supportBundleDir())
	if e != nil && !os.IsNotExist(e) {
		writeJSON(w, 503, map[string]string{"error": "bundle_list_unavailable"})
		return
	}
	items := []bundleMetadata{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".tar.gz.json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		m, err := readBundleMetadata(name)
		if err != nil {
			continue
		}
		if time.Now().After(m.ExpiresAt) {
			_ = os.Remove(filepath.Join(supportBundleDir(), name))
			_ = os.Remove(filepath.Join(supportBundleDir(), entry.Name()))
			continue
		}
		if scope.System {
			if m.Scope != "platform" {
				continue
			}
		} else if m.Scope != "tenant" || m.TenantID != scope.TenantID {
			continue
		}
		if r.authorizeBundle(req, name) {
			items = append(items, m)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].GeneratedAt.After(items[j].GeneratedAt) })
	if err := r.recordOperationsAccess(req, scope, "List Support Bundles"); err != nil {
		writeJSON(w, 503, map[string]string{"error": "scope_audit_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (r *Router) collectTenantSupportBundle(root string, hours int, tenant string) error {
	clusters, e := r.store.ListClusters()
	if e != nil {
		return e
	}
	summaries := []map[string]any{}
	for _, c := range clusters {
		if c.TenantID == tenant {
			summaries = append(summaries, map[string]any{"id": c.ID, "name": c.Name, "status": c.Status, "connectionStatus": c.ConnectionStatus, "lastSeenAt": c.LastSeenAt, "agentVersion": c.AgentVersion, "veleroVersion": c.VeleroVersion})
		}
	}
	if e = writeBundleJSON(root, "clusters.json", summaries); e != nil {
		return e
	}
	tasks, e := r.store.ListTasks("")
	if e != nil {
		return e
	}
	safeTasks := []map[string]any{}
	for _, t := range tasks {
		if t.TenantID == tenant {
			safeTasks = append(safeTasks, map[string]any{"id": t.ID, "type": t.Type, "status": t.Status, "errorCode": t.ErrorCode, "errorMessage": redactSensitive(t.ErrorMessage), "clusterId": t.ClusterID, "createdAt": t.CreatedAt, "completedAt": t.CompletedAt})
		}
	}
	if e = writeBundleJSON(root, "tasks.json", safeTasks); e != nil {
		return e
	}
	logs, e := r.store.ListDiagnosticLogs(store.DiagnosticLogFilter{TenantID: tenant, Scope: "tenant", Source: "cluster", Limit: 5000, From: time.Now().Add(-time.Duration(hours) * time.Hour)})
	if e != nil {
		return e
	}
	if e = writeBundleJSON(root, "cluster-logs.json", logs); e != nil {
		return e
	}
	return writeText(root, "collection.txt", "Tenant-scoped retained diagnostics only. Host commands, platform logs, task payloads, credentials, kubeconfigs and application data are excluded. Up to 5000 retained log entries; use Diagnostic Logs for narrower time ranges when this limit is reached.\n")
}

func purgeExpiredSupportBundles(now time.Time) {
	entries, err := os.ReadDir(supportBundleDir())
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".tar.gz.json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		m, e := readBundleMetadata(name)
		if e == nil && !m.ExpiresAt.IsZero() && now.After(m.ExpiresAt) {
			if e = os.Remove(filepath.Join(supportBundleDir(), name)); e == nil || os.IsNotExist(e) {
				_ = os.Remove(filepath.Join(supportBundleDir(), entry.Name()))
			}
		}
	}
}
