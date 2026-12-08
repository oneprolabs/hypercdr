package httpserver

import (
	"encoding/json"
	"hypercdr-platform/platform/backend/internal/config"
	"hypercdr-platform/platform/backend/internal/store"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRawDiagnosticLogsRequireAdministrator(t *testing.T) {
	for _, edition := range []string{"community", "enterprise"} {
		r := &Router{productInfo: ProductInfo{Edition: edition}}
		for _, u := range []store.User{
			{Role: "operator"},
			{Role: "operator", RoleID: "custom", Permissions: []string{"resources.view", "diagnostics.manage"}},
			{Role: "viewer"},
		} {
			for _, endpoint := range []struct{ method, path string }{
				{"GET", "/api/v1/diagnostic-logs"}, {"HEAD", "/api/v1/diagnostic-logs"},
				{"GET", "/api/v1/diagnostic-logs/export"}, {"GET", "/api/v1/diagnostic-log-sources"},
				{"POST", "/api/v1/clusters/id/logs/collect"}, {"POST", "/api/v1/clusters/id/logs/search"},
			} {
				w := httptest.NewRecorder()
				if r.authorizeBusinessRequest(w, httptest.NewRequest(endpoint.method, endpoint.path, nil), u) || w.Code != 403 {
					t.Fatalf("%s %s %s role %s: expected forbidden, got %d", edition, endpoint.method, endpoint.path, u.Role, w.Code)
				}
			}
		}
		for _, u := range []store.User{{Role: "admin"}, {Role: "operator", SystemAdmin: true}} {
			if !r.authorizeBusinessRequest(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/diagnostic-logs", nil), u) {
				t.Fatal("administrator denied")
			}
		}
		if !r.authorizeBusinessRequest(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/tasks/id/events", nil), store.User{Role: "operator"}) {
			t.Fatal("business task events denied")
		}
	}
}

func TestOperatorAuditVisibilityFiltersBeforePagination(t *testing.T) {
	repo := newTestStore(t)
	admin := testAdmin(t, repo)
	for _, action := range []string{"Start Sync", "Start Drill", "Change Password", "Create User", "Start Platform Upgrade", "Update Profile", "unknown future admin action"} {
		if _, err := repo.CreateAuditLog(store.AuditLogInput{ActorID: admin.ID, Actor: admin.Email, Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	tenant, err := repo.CreateTenant(store.TenantInput{Name: "foreign-log-test", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := repo.CreateUser(tenant.ID, "foreign-log-test@example.com", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.CreateAuditLog(store.AuditLogInput{ActorID: foreign.ID, Action: "Start Sync"}); err != nil {
		t.Fatal(err)
	}
	r := &Router{store: repo, logger: slog.Default()}
	operator := store.User{Role: "operator", TenantID: admin.TenantID}
	for _, tc := range []struct {
		user  store.User
		query string
		want  int
	}{
		{operator, "?limit=1", 1}, {operator, "?limit=1&offset=1", 1}, {operator, "?limit=1&offset=2", 0},
		{admin, "", 7},
	} {
		w := httptest.NewRecorder()
		req := tenantRequest(httptest.NewRequest("GET", "/api/v1/audit-logs"+tc.query, nil), tc.user)
		r.listAuditLogs(w, req)
		var body struct {
			Items []store.AuditLog `json:"items"`
		}
		if w.Code != 200 {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != tc.want {
			t.Fatalf("role=%s query=%s got %d want %d", tc.user.Role, tc.query, len(body.Items), tc.want)
		}
		for _, item := range body.Items {
			if item.TenantID != admin.TenantID {
				t.Fatal("foreign audit leaked")
			}
			if tc.user.Role == "operator" && (item.ActorID != admin.ID || (item.Action != "Start Sync" && item.Action != "Start Drill") || item.Payload != nil) {
				t.Fatalf("unexpected operator audit: %#v", item)
			}
		}
	}
	w := httptest.NewRecorder()
	operator.RoleID = "custom"
	operator.Permissions = nil
	r.listAuditLogs(w, tenantRequest(httptest.NewRequest("GET", "/api/v1/audit-logs", nil), operator))
	if w.Code != 403 {
		t.Fatal("user without resource visibility was allowed")
	}
	items, err := repo.ListTenantAuditLogsByActions(admin.TenantID, []string{}, 10, 0)
	if err != nil || len(items) != 0 {
		t.Fatalf("empty action list should grant nothing: %v %v", items, err)
	}
}

func TestOperatorRawDiagnosticAPIsDenied(t *testing.T) {
	repo := newTestStore(t)
	admin := testAdmin(t, repo)
	operator, err := repo.CreateUser(admin.TenantID, "operator-log-access@example.com", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = repo.SetUserPassword(operator.ID, "test-password", false); err != nil {
		t.Fatal(err)
	}
	session, err := repo.CreatePlatformSession(operator.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewRouter(config.Config{}, slog.Default(), repo)
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/v1/diagnostic-logs?tenantId=other&source=platform&scope=system"},
		{"GET", "/api/v1/diagnostic-logs?source=cluster"},
		{"GET", "/api/v1/diagnostic-logs/export?format=json"},
		{"GET", "/api/v1/diagnostic-log-sources"},
		{"POST", "/api/v1/clusters/11111111-1111-1111-1111-111111111111/logs/search"},
		{"POST", "/api/v1/clusters/11111111-1111-1111-1111-111111111111/logs/collect"},
	} {
		req := httptest.NewRequest(ep.method, ep.path, nil)
		req.Header.Set("Authorization", "Bearer "+session.Token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("%s %s: %d %s", ep.method, ep.path, w.Code, w.Body.String())
		}
	}
}
