package httpserver

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"hypercdr-platform/platform/backend/internal/store"
)

func TestTakeoverEvidenceDisplaysLoginAndPreservesActorID(t *testing.T) {
	repo := newTestStore(t)
	actor := testAdmin(t, repo)
	task, err := repo.CreateTask(store.TaskInput{Type: "takeover", Status: "succeeded", TenantID: actor.TenantID})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"business_validation", "traffic_switch", "source_isolation"} {
		if _, err := repo.ConfirmTakeoverStep(task.ID, actor.TenantID, actor.ID, step); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.ConfirmTakeover(task.ID, actor.TenantID, actor.ID); err != nil {
		t.Fatal(err)
	}
	req := tenantRequest(httptest.NewRequest("GET", "/", nil), actor)
	req.SetPathValue("id", task.ID)
	response := httptest.NewRecorder()
	(&Router{store: repo}).takeoverConfirmation(response, req)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var result takeoverConfirmationResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "taken_over" || len(result.Steps) != 3 {
		t.Fatalf("unexpected lifecycle: %+v", result)
	}
	if result.Confirmation.ConfirmedBy != actor.ID || result.Confirmation.ConfirmedLogin != actor.Username {
		t.Fatalf("unexpected confirmation: %+v", result.Confirmation)
	}
	for _, step := range result.Steps {
		if step.ConfirmedBy != actor.ID || step.ConfirmedLogin != actor.Username {
			t.Fatalf("unexpected evidence: %+v", step)
		}
	}
}

func TestTakeoverConfirmationRequiresExplicitAcknowledgement(t *testing.T) {
	repo := newTestStore(t)
	task, err := repo.CreateTask(store.TaskInput{Type: "takeover", Status: "succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	router := &Router{store: repo}
	actor := store.User{ID: "operator", TenantID: task.TenantID, Role: "admin"}
	for _, scenario := range []struct {
		body   string
		status int
	}{
		{`{}`, 400},
		{`{"sourceIsolated":true,"businessValidated":true}`, 400},
		{`{"sourceIsolated":true,"businessValidated":true,"trafficSwitched":true}`, 409},
		{`{"step":"traffic_switch","acknowledged":true}`, 409},
		{`{"step":"business_validation"}`, 400},
		{`{"step":"business_validation","acknowledged":true}`, 200},
		{`{"step":"traffic_switch","acknowledged":true}`, 200},
		{`{"step":"source_isolation","acknowledged":true}`, 200},
		{`{"sourceIsolated":true,"businessValidated":true,"trafficSwitched":true}`, 200},
	} {
		req := tenantRequest(httptest.NewRequest("POST", "/api/v1/tasks/"+task.ID+"/takeover-confirmation", strings.NewReader(scenario.body)), actor)
		req.SetPathValue("id", task.ID)
		response := httptest.NewRecorder()
		router.takeoverConfirmation(response, req)
		if response.Code != scenario.status {
			t.Fatalf("status=%d expected=%d body=%s", response.Code, scenario.status, response.Body.String())
		}
	}
	actor.TenantID = "00000000-0000-0000-0000-000000000099"
	req := tenantRequest(httptest.NewRequest("GET", "/", nil), actor)
	req.SetPathValue("id", task.ID)
	response := httptest.NewRecorder()
	router.takeoverConfirmation(response, req)
	if response.Code != 404 {
		t.Fatalf("cross-tenant read returned %d", response.Code)
	}
	actor.TenantID = task.TenantID
	actor.Role = "viewer"
	req = tenantRequest(httptest.NewRequest("POST", "/", strings.NewReader(`{"sourceIsolated":true,"businessValidated":true,"trafficSwitched":true}`)), actor)
	req.SetPathValue("id", task.ID)
	response = httptest.NewRecorder()
	router.takeoverConfirmation(response, req)
	if response.Code != 403 {
		t.Fatalf("unprivileged confirmation returned %d", response.Code)
	}
	req = httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("id", task.ID)
	response = httptest.NewRecorder()
	router.takeoverConfirmation(response, req)
	if response.Code != 401 {
		t.Fatalf("unauthenticated read returned %d", response.Code)
	}
}
