package store

import (
	"context"
	"testing"
	"time"
)

func TestEnableSnapshotStorageValidationIsScopedAndIdempotent(t *testing.T) {
	repo := newTestStore(t)
	cluster, _ := seedPlanApplication(t, repo)
	task, err := repo.CreateTask(TaskInput{TenantID: cluster.TenantID, ClusterID: cluster.ID, Type: "storage-validation", Status: "queued", CommandID: NewPublicID(), Payload: map[string]any{"selection": "original"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.EnableSnapshotStorageValidation(context.Background(), cluster.TenantID, cluster.ID, task.ID); err == nil {
		t.Fatal("queued task was enabled")
	}
	if _, _, err := repo.UpdateTaskStatus(TaskStatusInput{TaskID: task.ID, Status: "succeeded", MarkDone: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnableSnapshotStorageValidation(context.Background(), cluster.TenantID, NewPublicID(), task.ID); err == nil {
		t.Fatal("wrong cluster was allowed to enable a check")
	}
	if err := repo.EnableSnapshotStorageValidation(context.Background(), "another-tenant", cluster.ID, task.ID); err == nil {
		t.Fatal("wrong tenant was allowed to enable a check")
	}
	var saved any
	for range 2 {
		if err := repo.EnableSnapshotStorageValidation(context.Background(), cluster.TenantID, cluster.ID, task.ID); err != nil {
			t.Fatal(err)
		}
		record, found, err := repo.GetTask(task.ID)
		if err != nil || !found {
			t.Fatalf("task unavailable: %v", err)
		}
		marker, _ := record.Payload["snapshotStorageSavedAt"].(string)
		stamp, err := time.Parse(time.RFC3339Nano, marker)
		if err != nil || stamp.Location() != time.UTC || record.Payload["selection"] != "original" || (saved != nil && saved != marker) {
			t.Fatalf("invalid or modified enabled record: %+v", record.Payload)
		}
		saved = marker
	}
}
