package httpserver

import (
	"encoding/json"
	"hypercdr-platform/platform/backend/internal/store"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTakeoverRetirementRequiresOwnershipAndSupportsRetry(t *testing.T) {
	repo := newTestStore(t)
	plan := testTenantPlan(t, repo, store.DefaultTenantID)
	task, err := repo.CreateTask(store.TaskInput{Type: "takeover", Status: "failed", ClusterID: plan.TargetClusterID, ProtectionPlanID: plan.ID, Payload: map[string]any{"targetNamespace": "takeover-isolated"}})
	if err != nil {
		t.Fatal(err)
	}
	router := &Router{store: repo, hub: newSessionHub(), logger: slog.Default()}
	actor := store.User{ID: "operator", TenantID: task.TenantID, Role: "admin"}
	request := func(body string) *httptest.ResponseRecorder {
		req := tenantRequest(httptest.NewRequest("POST", "/api/v1/tasks/"+task.ID+"/retire-takeover", strings.NewReader(body)), actor)
		req.SetPathValue("id", task.ID)
		response := httptest.NewRecorder()
		router.retireTakeoverTask(response, req)
		return response
	}
	const body = `{"confirmNamespaces":["takeover-isolated"],"businessMoved":true,"trafficRemoved":true,"dataLossAcknowledged":true}`
	if response := request(body); response.Code != 409 {
		t.Fatalf("legacy ownership accepted: %d %s", response.Code, response.Body.String())
	}
	recordTestRecoveryOwnership(t, repo, task, "takeover-isolated")
	if response := request(`{}`); response.Code != 400 {
		t.Fatalf("missing acknowledgements accepted: %d", response.Code)
	}
	response := request(body)
	if response.Code != 202 {
		t.Fatalf("retirement failed: %d %s", response.Code, response.Body.String())
	}
	var first taskActionResponse
	if err := json.Unmarshal(response.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Task.Payload["cleanupMode"] != "takeover" || first.Task.Payload["recoveryTaskId"] != task.ID {
		t.Fatalf("incorrect retirement command: %+v", first.Task.Payload)
	}
	if response := request(body); response.Code != 200 {
		t.Fatalf("duplicate retirement not reused: %d %s", response.Code, response.Body.String())
	}
	if _, _, err := repo.UpdateTaskStatus(store.TaskStatusInput{TaskID: first.Task.ID, Status: "failed", MarkDone: true}); err != nil {
		t.Fatal(err)
	}
	response = request(body)
	if response.Code != 202 {
		t.Fatalf("failed retirement cannot retry: %d %s", response.Code, response.Body.String())
	}
	current, _, err := repo.GetProtectionPlan(plan.ID)
	if err != nil || current.Status != plan.Status {
		t.Fatalf("retirement changed DR configuration: %s %v", current.Status, err)
	}
	router.markProtectionCleanupFailed(first.Task, "test failure")
	router.finishProtectionCleanupTask(first.Task, nil)
	current, _, err = repo.GetProtectionPlan(plan.ID)
	if err != nil || current.Status != plan.Status {
		t.Fatal("retirement finalization modified DR configuration")
	}
}
