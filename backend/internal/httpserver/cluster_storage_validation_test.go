package httpserver

import (
	"github.com/gorilla/websocket"
	"net/http/httptest"
	"strings"
	"testing"

	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

func TestStorageValidationTenantScopeAndPermissions(t *testing.T) {
	repo := newTestStore(t)
	actor := testAdmin(t, repo)
	own := testTenantCluster(t, repo, actor.TenantID, "storage-own")
	tenant, err := repo.CreateTenant(store.TenantInput{Name: "storage-foreign", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := testTenantCluster(t, repo, tenant.ID, "storage-foreign")
	router := &Router{store: repo}
	for _, scenario := range []struct {
		method, cluster, body string
		status                int
	}{
		{"GET", own.ID, "", 200}, {"GET", foreign.ID, "", 404}, {"POST", foreign.ID, `{}`, 404}, {"POST", own.ID, `{"storageClasses":[""]}`, 400},
		{"POST", own.ID, `{"sourceOnly":true}`, 400},
	} {
		req := tenantRequest(httptest.NewRequest(scenario.method, "/api/v1/clusters/"+scenario.cluster+"/storage-validation", strings.NewReader(scenario.body)), actor)
		req.SetPathValue("id", scenario.cluster)
		response := httptest.NewRecorder()
		router.clusterStorageValidation(response, req)
		if response.Code != scenario.status {
			t.Fatalf("%+v: %d %s", scenario, response.Code, response.Body.String())
		}
	}
	if businessPermission("POST", "/api/v1/clusters/id/storage-validation") != "cluster.manage" || taskOperationPermission("storage-validation") != "cluster.manage" {
		t.Fatal("storage validation permission missing")
	}
}

func TestSourceStorageValidationCapabilityResetsOnReconnect(t *testing.T) {
	hub := newSessionHub()
	first, second := &websocket.Conn{}, &websocket.Conn{}
	hub.set("cluster", first)
	if hub.supportsSourceStorageValidation("cluster") {
		t.Fatal("old Agent accepted")
	}
	hub.setSourceStorageValidationSupport("cluster", first, true)
	if !hub.supportsSourceStorageValidation("cluster") {
		t.Fatal("capability missing")
	}
	hub.set("cluster", second)
	hub.setSourceStorageValidationSupport("cluster", first, true)
	if hub.supportsSourceStorageValidation("cluster") {
		t.Fatal("capability leaked across connections")
	}
}

func TestSourceStorageValidationRejectsOldAgent(t *testing.T) {
	repo := newTestStore(t)
	actor := testAdmin(t, repo)
	cluster := testTenantCluster(t, repo, actor.TenantID, "old-storage-agent")
	hub := newSessionHub()
	hub.set(cluster.ID, &websocket.Conn{})
	router := &Router{store: repo, hub: hub}
	req := tenantRequest(httptest.NewRequest("POST", "/", strings.NewReader(`{"sourceOnly":true,"storageClasses":["business"]}`)), actor)
	req.SetPathValue("id", cluster.ID)
	response := httptest.NewRecorder()
	router.clusterStorageValidation(response, req)
	if response.Code != 409 || !strings.Contains(response.Body.String(), "Upgrade") {
		t.Fatalf("old Agent was not rejected: %d %s", response.Code, response.Body.String())
	}
}

func TestStorageValidationTaskPayloadSurvivesProgressAndCompletion(t *testing.T) {
	data := map[string]any{"kind": "StorageValidation", "classes": []any{map[string]any{"name": "test"}}, "results": []any{map[string]any{"storageClass": "test", "status": "passed"}}}
	for _, patch := range []map[string]any{taskProgressPayloadPatch(protocol.TaskProgressPayload{Velero: data}), taskCompletedPayloadPatch(protocol.TaskCompletedPayload{Velero: data})} {
		if patch["storageValidation"] == nil {
			t.Fatalf("validation result lost: %+v", patch)
		}
	}
}
