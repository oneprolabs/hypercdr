package httpserver

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

func TestEditProtectionPlanKeepsIdentityAndHistory(t *testing.T) {
	repo := newTestStore(t)
	source := seedSchedulerCluster(t, repo)
	target := seedSchedulerCluster(t, repo)
	app := seedSchedulerApplication(t, repo, source, "edit-plan")
	storage, err := repo.CreateStorageRepository(store.StorageRepositoryInput{Name: "edit", Type: "s3", Endpoint: "http://minio:9000", Bucket: "edit"})
	if err != nil {
		t.Fatal(err)
	}
	input := store.ProtectionPlanInput{SourceClusterID: source, AppID: app.ID, StorageRepoID: storage.ID, TargetClusterID: source, Status: "active"}
	plan, err := repo.CreateProtectionPlan(input)
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err = repo.GetProtectionPlan(plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	history, err := repo.CreateTask(store.TaskInput{ClusterID: source, ProtectionPlanID: plan.ID, Type: "backup", Status: "succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.UpsertProtectionPlanSchedule(store.ProtectionPlanScheduleInput{ProtectionPlanID: plan.ID, Enabled: true, NextFireAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	r := &Router{store: repo, logger: slog.Default(), hub: newSessionHub(), workersClosing: true}
	input.TargetClusterID = target
	input.ResourceSelection = store.ResourceSelection{Mode: "exclude", NamespaceScoped: []string{"events"}}
	raw, _ := json.Marshal(input)
	save := func(actor store.User) *httptest.ResponseRecorder {
		req := tenantRequest(httptest.NewRequest("PUT", "/api/v1/protection-plans/"+plan.ID, strings.NewReader(string(raw))), actor)
		req.SetPathValue("id", plan.ID)
		res := httptest.NewRecorder()
		r.tenantGuard("plan", r.createProtectionPlan)(res, req)
		return res
	}
	res := save(store.User{TenantID: store.DefaultTenantID})
	if res.Code != 200 {
		t.Fatalf("save: %d %s", res.Code, res.Body.String())
	}
	updated, ok, err := repo.GetProtectionPlan(plan.ID)
	if err != nil || !ok || updated.TargetClusterID != target || !updated.CreatedAt.Equal(plan.CreatedAt) || updated.ResourceSelection.Mode != "exclude" {
		t.Fatalf("updated=%+v ok=%v err=%v", updated, ok, err)
	}
	schedule, found, err := repo.GetProtectionPlanSchedule(plan.ID)
	if err != nil || !found || schedule.Enabled {
		t.Fatalf("previous schedule not paused: %+v %v", schedule, err)
	}
	plans, _ := repo.ListProtectionPlans(source)
	if len(plans) != 1 {
		t.Fatalf("created duplicate: %d", len(plans))
	}
	task, ok, err := repo.GetTask(history.ID)
	if err != nil || !ok || task.ProtectionPlanID != plan.ID {
		t.Fatalf("history lost: %+v %v", task, err)
	}
	foreign, _ := repo.CreateTenant(store.TenantInput{Name: "other", Status: "active"})
	if res := save(store.User{TenantID: foreign.ID}); res.Code != 404 {
		t.Fatalf("foreign edit: %d %s", res.Code, res.Body.String())
	}
	// Once configuration is ready, an active backup must still block editing.
	_, _, _ = repo.UpdateProtectionPlanStatus(plan.ID, "active")
	_, err = repo.CreateTask(store.TaskInput{ClusterID: source, ProtectionPlanID: plan.ID, Type: "backup", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if res := save(store.User{TenantID: store.DefaultTenantID}); res.Code != 409 {
		t.Fatalf("active work edit: %d %s", res.Code, res.Body.String())
	}
	unchanged, _, _ := repo.GetProtectionPlan(plan.ID)
	if unchanged.Status != "active" {
		t.Fatalf("rejected edit changed status: %s", unchanged.Status)
	}
}

func TestEditLegacyCSIPlanRequiresSavedStorage(t *testing.T) {
	repo := newTestStore(t)
	cluster := seedSchedulerCluster(t, repo)
	app := seedSchedulerApplication(t, repo, cluster, "app")
	storage, err := repo.CreateStorageRepository(store.StorageRepositoryInput{Name: "legacy-csi", Type: "s3", Bucket: "test"})
	if err != nil {
		t.Fatal(err)
	}
	input := store.ProtectionPlanInput{
		SourceClusterID: cluster, AppID: app.ID, StorageRepoID: storage.ID, Status: "active",
		DataProtection: store.DataProtectionSettings{Mode: "snapshot-crash-consistent"},
	}
	plan, err := repo.CreateProtectionPlan(input)
	if err != nil {
		t.Fatal(err)
	}
	r := &Router{store: repo, logger: slog.Default(), hub: newSessionHub(), workersClosing: true, inventory: map[string]inventoryRequestStatus{}}
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
		if err == nil {
			accepted <- conn
		}
	}))
	defer server.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn := <-accepted
	defer conn.Close()
	r.hub.set(cluster, conn)
	r.hub.setSnapshotBackupSupport(cluster, conn, true)
	r.hub.setSnapshotStorageSelectionSupport(cluster, conn, true)

	save := func(want int) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := tenantRequest(httptest.NewRequest("PUT", "/api/v1/protection-plans/"+plan.ID, strings.NewReader(string(raw))), store.User{TenantID: store.DefaultTenantID})
		req.SetPathValue("id", plan.ID)
		response := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.createProtectionPlan(response, req)
		}()
		if err := client.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var message protocol.Message[protocol.InventoryRequestPayload]
		if err := client.ReadJSON(&message); err != nil {
			t.Fatalf("expected live storage check before save: %v", err)
		}
		report := snapshotTestReport(message.Payload.RequestID)
		report.Scope = protocol.SnapshotStorageInventoryScope
		volume := &report.Capabilities[1]
		volume.Driver = "test.csi"
		volume.Fields["storageClass"] = "business"
		volume.Fields["snapshotStorageCandidates"] = `{"snapshot":"snapshot-proof"}`
		volume.Fields["temporaryStorageCandidates"] = `{"dedicated":"temporary-proof"}`
		r.completeInventoryRequest(cluster, report)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("edit did not finish")
		}
		if response.Code != want || want == http.StatusConflict && !strings.Contains(response.Body.String(), "snapshot_storage_not_ready") {
			t.Fatalf("save: %d %s", response.Code, response.Body.String())
		}
	}
	save(http.StatusConflict)
	stored, ok, err := repo.GetProtectionPlan(plan.ID)
	if err != nil || !ok || stored.Status != "active" || stored.DataProtection.SnapshotStorageRequired {
		t.Fatalf("failed edit changed saved plan: status=%s required=%v found=%v err=%v", stored.Status, stored.DataProtection.SnapshotStorageRequired, ok, err)
	}
	_, err = repo.CreateTask(store.TaskInput{
		TenantID: store.DefaultTenantID, ClusterID: cluster, Type: "storage-validation", Status: "succeeded",
		Payload: map[string]any{
			"sourceOnly": true, "storageClasses": []string{"business"},
			"snapshotStorageSavedAt": time.Now().UTC().Format(time.RFC3339Nano),
			"selection":              map[string]any{"namespace": "app", "pvc": "data", "snapshotClass": "snapshot", "existingTemporaryClass": "dedicated"},
			"storageValidation": map[string]any{"results": []snapshotStorageProof{{
				StorageClass: "business", Driver: "test.csi", SnapshotClass: "snapshot", Fingerprint: "snapshot-proof",
				TemporaryStorageClass: "dedicated", TemporaryFingerprint: "temporary-proof", Status: "passed", CompletedAt: time.Now().UTC(),
			}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	save(http.StatusOK)
	stored, ok, err = repo.GetProtectionPlan(plan.ID)
	if err != nil || !ok || !stored.DataProtection.SnapshotStorageRequired {
		t.Fatalf("saved plan did not adopt validated storage: found=%v err=%v", ok, err)
	}
	task, err := repo.CreateTask(store.TaskInput{TenantID: store.DefaultTenantID, ClusterID: cluster, ProtectionPlanID: plan.ID, Type: "backup", Status: "queued", CommandID: store.NewPublicID()})
	if err != nil {
		t.Fatal(err)
	}
	if !boolPayload(task.Payload, "snapshotStorageRequired") {
		t.Fatal("next backup did not inherit the stored requirement")
	}
	dispatch, err := r.buildStoredTaskDispatch(task)
	if err != nil || dispatch.Payload.Backup == nil || dispatch.Payload.Backup.SnapshotStorage == nil {
		t.Fatalf("next backup did not receive the saved configuration: %v", err)
	}
	classes := *dispatch.Payload.Backup.SnapshotStorage
	if len(classes) != 1 || classes[0].SnapshotClass != "snapshot" || classes[0].TemporaryStorageClass != "dedicated" {
		t.Fatalf("next backup received unexpected classes: %+v", classes)
	}
}
