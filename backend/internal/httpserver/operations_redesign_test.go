package httpserver

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"hypercdr-platform/platform/backend/internal/store"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOperationsHealthCurrentEvidence(t *testing.T) {
	now := time.Now().UTC()
	scope := operationScope{TenantID: "own"}
	clusters := []store.Cluster{{ID: "ok", TenantID: "own", Status: "healthy", ConnectionStatus: "online", LastSeenAt: now}, {ID: "stale", TenantID: "own", Status: "healthy", ConnectionStatus: "online", LastSeenAt: now.Add(-5 * time.Minute)}, {ID: "foreign", TenantID: "other", ConnectionStatus: "offline"}}
	repos := []store.StorageRepository{{ID: "old", TenantID: "own", Status: "connected", LastValidatedAt: now.Add(-48 * time.Hour)}, {ID: "current", TenantID: "own", Status: "connected", LastValidatedAt: now}}
	tasks := []store.Task{{ID: "old-backup", TenantID: "own", Type: "backup", Status: "failed"}, {ID: "cleanup-old", TenantID: "own", Type: "protection-cleanup", Status: "failed", ProtectionPlanID: "p", CreatedAt: now.Add(-time.Hour)}, {ID: "cleanup-retry", TenantID: "own", Type: "protection-cleanup", Status: "succeeded", ProtectionPlanID: "p", CreatedAt: now}, {ID: "running", TenantID: "own", Type: "backup", Status: "running"}}
	response := buildOperationsHealth(scope, clusters, repos, tasks, now)
	if len(response.Issues) != 2 || response.Status != "unknown" || response.RunningTasks != 1 {
		t.Fatalf("unexpected health: %#v", response)
	}
	for _, issue := range response.Issues {
		if issue.Severity != "unknown" || issue.TenantID != "own" {
			t.Fatalf("unexpected issue %#v", issue)
		}
	}
	clusters[1].LastSeenAt = now
	repos[0].LastValidatedAt = now
	recovered := buildOperationsHealth(scope, clusters, repos, tasks, now)
	if len(recovered.Issues) != 0 || recovered.Status != "healthy" {
		t.Fatalf("recovered condition retained %#v", recovered)
	}
}
func TestOperationsAuditFilteringAndSubmission(t *testing.T) {
	repo := newTestStore(t)
	admin := testAdmin(t, repo)
	r := &Router{store: repo, logger: slog.Default()}
	for _, action := range []string{"Start Drill", "Start Platform Upgrade", "Change Password", "Start Sync"} {
		_, err := repo.CreateAuditLog(store.AuditLogInput{ActorID: admin.ID, Action: action, ResourceType: "Tasks", ResourceID: "11111111-1111-1111-1111-111111111111", ResourceName: "sample"})
		if err != nil {
			t.Fatal(err)
		}
	}
	user := admin
	user.SystemAdmin = false
	user.Role = "admin"
	request := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.listAuditLogs(w, tenantRequest(httptest.NewRequest("GET", path, nil), user))
		return w
	}
	w := request("/api/v1/audit-logs?category=business&q=Drill&limit=1")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var response auditListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Result != "Submitted" || response.Items[0].TaskID == "" {
		t.Fatalf("wrong submission %#v", response)
	}
	if w = request("/api/v1/audit-logs?category=platform"); w.Code != 403 {
		t.Fatal("tenant admin read platform audit")
	}
	user.Role = "operator"
	if w = request("/api/v1/audit-logs?category=tenant"); w.Code != 403 {
		t.Fatal("operator read account audit")
	}
	user.Role = "admin"
	req := tenantRequest(httptest.NewRequest("GET", "/api/v1/audit-logs/export?category=business&q=Drill", nil), user)
	w = httptest.NewRecorder()
	r.exportAuditLogs(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Submitted") || strings.Contains(w.Body.String(), "Change Password") {
		t.Fatalf("bad filtered export %d %s", w.Code, w.Body.String())
	}
}
func TestOperationsTenantBundleIsolation(t *testing.T) {
	repo := newTestStore(t)
	admin := testAdmin(t, repo)
	tenantAdmin := admin
	tenantAdmin.SystemAdmin = false
	r := &Router{store: repo, logger: slog.Default()}
	directory := t.TempDir()
	t.Setenv("HCDR_SUPPORT_BUNDLE_DIR", directory)
	req := tenantRequest(httptest.NewRequest("POST", "/api/v1/support-bundles", strings.NewReader(`{"description":"sample","scope":"tenant"}`)), tenantAdmin)
	w := httptest.NewRecorder()
	r.createSupportBundle(w, req)
	if w.Code != 201 {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var bundle supportBundleResponse
	if err := json.Unmarshal(w.Body.Bytes(), &bundle); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filepath.Join(directory, bundle.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	archive := tar.NewReader(gz)
	for {
		header, e := archive.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if strings.HasPrefix(header.Name, "platform/") || strings.HasPrefix(header.Name, "database/") {
			t.Fatalf("host collection leaked: %s", header.Name)
		}
	}
	metadata, err := readBundleMetadata(bundle.Name)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Scope != "tenant" || metadata.TenantID != admin.TenantID {
		t.Fatalf("missing ownership %#v", metadata)
	}
	ownReq := tenantRequest(httptest.NewRequest("GET", "/api/v1/support-bundles/"+bundle.Name+"/download", nil), tenantAdmin)
	ownReq.SetPathValue("name", bundle.Name)
	w = httptest.NewRecorder()
	r.downloadSupportBundle(w, ownReq)
	if w.Code != 200 {
		t.Fatalf("own download %d", w.Code)
	}
	foreign := tenantAdmin
	foreign.TenantID = "foreign"
	foreignReq := tenantRequest(httptest.NewRequest("GET", "/api/v1/support-bundles/"+bundle.Name+"/download", nil), foreign)
	foreignReq.SetPathValue("name", bundle.Name)
	w = httptest.NewRecorder()
	r.downloadSupportBundle(w, foreignReq)
	if w.Code != 404 {
		t.Fatalf("foreign bundle exposed: %d", w.Code)
	}
	metadata.ExpiresAt = time.Now().Add(-time.Hour)
	raw, _ := json.Marshal(metadata)
	if err = os.WriteFile(filepath.Join(directory, bundle.Name+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r.listSupportBundles(w, tenantRequest(httptest.NewRequest("GET", "/api/v1/support-bundles", nil), tenantAdmin))
	if _, err = os.Stat(filepath.Join(directory, bundle.Name)); !os.IsNotExist(err) {
		t.Fatal("expired archive retained")
	}
}
func TestOperationsExplicitScopes(t *testing.T) {
	r := &Router{}
	u := store.User{ID: "x", TenantID: "own", Role: "admin"}
	for _, path := range []string{"/?tenantId=other", "/?scope=system"} {
		req := tenantRequest(httptest.NewRequest("GET", path, nil), u)
		if _, err := r.operationsScope(req, true); err == nil {
			t.Fatalf("forged scope accepted %s", path)
		}
	}
	if redactSensitive(`{"password":"hunter2","secretKey":"hidden"}`) == `{"password":"hunter2","secretKey":"hidden"}` {
		t.Fatal("JSON secrets not redacted")
	}
}

func TestOperationsTenantDiagnosticsCannotReadPlatform(t *testing.T) {
	repo := newTestStore(t)
	admin := testAdmin(t, repo)
	r := &Router{store: repo, logger: slog.Default()}
	u := admin
	u.SystemAdmin = false
	for _, component := range []string{"platform-api", "velero"} {
		if _, err := repo.CreateDiagnosticLog(store.DiagnosticLogInput{TenantID: u.TenantID, Scope: "tenant", Component: component, Message: "private " + component, EventAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/api/v1/diagnostic-logs?source=platform", "/api/v1/diagnostic-logs?scope=system"} {
		req := tenantRequest(httptest.NewRequest("GET", path, nil), u)
		w := httptest.NewRecorder()
		r.listDiagnosticLogs(w, req)
		if w.Code != 403 {
			t.Fatalf("tenant read platform logs %d", w.Code)
		}
	}
	req := tenantRequest(httptest.NewRequest("GET", "/api/v1/diagnostic-logs", nil), u)
	w := httptest.NewRecorder()
	r.listDiagnosticLogs(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private platform-api") || !strings.Contains(w.Body.String(), "private velero") {
		t.Fatalf("default did not isolate cluster logs: %d %s", w.Code, w.Body.String())
	}
}

func TestOperationsHealthCleanupRecoveryPending(t *testing.T) {
	now := time.Now().UTC()
	tasks := []store.Task{{ID: "old", TenantID: "own", Type: "drill-cleanup", Status: "failed", ProtectionPlanID: "p", CreatedAt: now.Add(-time.Hour)}, {ID: "retry", TenantID: "own", Type: "drill-cleanup", Status: "running", ProtectionPlanID: "p", CreatedAt: now}}
	result := buildOperationsHealth(operationScope{TenantID: "own"}, nil, nil, tasks, now)
	if result.Status != "degraded" || len(result.Issues) != 1 || result.Issues[0].Title != "Cleanup recovery in progress" {
		t.Fatalf("retry falsely reported recovery: %#v", result)
	}
}
