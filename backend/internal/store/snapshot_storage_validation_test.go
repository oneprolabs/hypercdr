package store

import (
	"context"
	"errors"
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

func TestBackupStorageClassDeletionRejectsSavedReference(t *testing.T) {
	repo := newTestStore(t)
	cluster, _ := seedPlanApplication(t, repo)
	input := TaskInput{TenantID: cluster.TenantID, ClusterID: cluster.ID, Type: "storage-validation", Status: "succeeded", CommandID: NewPublicID(), Payload: map[string]any{
		"snapshotStorageSavedAt": time.Now().UTC().Format(time.RFC3339Nano),
		"storageValidation":      map[string]any{"results": []any{map[string]any{"status": "passed", "storageClass": "business", "driver": "csi", "temporaryStorageClass": "backup"}}},
	}}
	if _, err := repo.CreateTask(input); err != nil {
		t.Fatal(err)
	}
	input.Status, input.CommandID = "queued", NewPublicID()
	input.Payload = map[string]any{"selection": map[string]any{"deleteStorageClass": "backup"}}
	if _, err := repo.CreateTask(input); !errors.Is(err, ErrBackupStorageClassReferenced) {
		t.Fatalf("referenced class delete returned %v", err)
	}
}

func TestClearSnapshotStorageValidationPreservesHistoryWithoutRestoringAnOlderConfiguration(t *testing.T) {
	repo := newTestStore(t)
	cluster, _ := seedPlanApplication(t, repo)
	ctx := context.Background()
	create := func(class string, savedAt time.Time) Task {
		t.Helper()
		task, err := repo.CreateTask(TaskInput{TenantID: cluster.TenantID, ClusterID: cluster.ID, Type: "storage-validation", Status: "succeeded", CommandID: NewPublicID(), Payload: map[string]any{
			"snapshotStorageSavedAt": savedAt.UTC().Format(time.RFC3339Nano),
			"storageValidation":      map[string]any{"results": []any{map[string]any{"status": "passed", "storageClass": class, "driver": "csi"}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := repo.UpdateTaskStatus(TaskStatusInput{TaskID: task.ID, Status: "succeeded", MarkDone: true}); err != nil {
			t.Fatal(err)
		}
		return task
	}
	now := time.Now()
	old := create("business", now.Add(-time.Minute))
	latest := create("business", now)
	other := create("other", now)
	if err := repo.ClearSnapshotStorageValidation(ctx, cluster.TenantID, cluster.ID, old.ID, "business", "csi"); err == nil {
		t.Fatal("stale configuration cleared the latest save")
	}
	if err := repo.ClearSnapshotStorageValidation(ctx, cluster.TenantID, cluster.ID, latest.ID, "business", "csi"); err != nil {
		t.Fatal(err)
	}
	for _, task := range []Task{old, latest} {
		record, found, err := repo.GetTask(task.ID)
		if err != nil || !found || record.Payload["snapshotStorageSavedAt"] != nil || record.Payload["snapshotStorageClearedAt"] == nil || record.Payload["storageValidation"] == nil {
			t.Fatalf("expected cleared configuration with preserved proof: record=%+v err=%v", record, err)
		}
		if err := repo.EnableSnapshotStorageValidation(ctx, cluster.TenantID, cluster.ID, task.ID); err == nil {
			t.Fatal("cleared validation could be saved again")
		}
	}
	record, found, err := repo.GetTask(other.ID)
	if err != nil || !found || record.Payload["snapshotStorageSavedAt"] == nil || record.Payload["snapshotStorageClearedAt"] != nil {
		t.Fatalf("unrelated configuration changed: record=%+v err=%v", record, err)
	}
}
