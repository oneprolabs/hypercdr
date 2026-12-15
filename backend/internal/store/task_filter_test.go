package store

import (
	"context"
	"slices"
	"testing"
)

func TestTaskSummaryPreservesDrillCleanupIdentity(t *testing.T) {
	repo := newTestStore(t)
	cleanup, err := repo.CreateTask(TaskInput{
		TenantID: DefaultTenantID, Type: "protection-cleanup", Status: "succeeded",
		Payload: map[string]any{
			"cleanupMode": "drill", "drillTaskId": NewPublicID(),
			"drillNamespaces":  []string{"default-drill-test", "database-drill"},
			"technicalDetails": map[string]any{"large": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListTasksFiltered(TaskFilter{TenantID: DefaultTenantID, Summary: true, Types: []string{"protection-cleanup"}})
	if err != nil || len(items) != 1 {
		t.Fatalf("summary items=%v err=%v", items, err)
	}
	payload := items[0].Payload
	if payload["cleanupMode"] != "drill" || payload["drillTaskId"] != cleanup.Payload["drillTaskId"] {
		t.Fatalf("cleanup identity lost in task summary: %#v", payload)
	}
	namespaces, ok := payload["drillNamespaces"].([]any)
	if !ok || len(namespaces) != 2 || namespaces[0] != "default-drill-test" || namespaces[1] != "database-drill" {
		t.Fatalf("cleaned namespaces lost in task summary: %#v", payload)
	}
	if _, present := payload["technicalDetails"]; present {
		t.Fatal("summary must remain compact")
	}
}

func TestPlanTaskBatchKeepsLatestPointersAndAllActiveTasks(t *testing.T) {
	repo := newTestStore(t)
	planIDs := []string{}
	want := map[string]bool{}
	activeIDs := []string{}
	for planIndex := 0; planIndex < 3; planIndex++ {
		cluster, app := seedPlanApplication(t, repo)
		plan, err := repo.CreateProtectionPlan(ProtectionPlanInput{TenantID: DefaultTenantID, SourceClusterID: cluster.ID, AppID: app.ID, Status: "active"})
		if err != nil {
			t.Fatal(err)
		}
		if planIndex < 2 {
			planIDs = append(planIDs, plan.ID)
		}
		for _, taskType := range []string{"backup", "drill"} {
			for taskIndex := 0; taskIndex < 8; taskIndex++ {
				task, err := repo.CreateTask(TaskInput{TenantID: DefaultTenantID, ProtectionPlanID: plan.ID, Type: taskType, Status: "succeeded", SuppressLatestPointer: taskIndex == 7})
				if err != nil {
					t.Fatal(err)
				}
				if planIndex < 2 && (taskIndex < 2 || taskIndex >= 6) {
					want[task.ID] = true
				}
				if taskIndex < 2 {
					activeIDs = append(activeIDs, task.ID)
				}
			}
		}
	}
	for _, taskID := range activeIDs {
		if _, err := repo.db.Exec(`update tasks set status='running' where id=$1`, taskID); err != nil {
			t.Fatal(err)
		}
	}
	items, err := repo.ListTasksFiltered(TaskFilter{TenantID: DefaultTenantID, ProtectionPlanIDs: planIDs, LatestPerPlanType: true, Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != len(want) {
		t.Fatalf("got %d tasks, want %d", len(items), len(want))
	}
	for _, item := range items {
		if !want[item.ID] {
			t.Fatalf("unexpected historical or unrelated task %s", item.ID)
		}
	}
	items, err = repo.ListTasksFiltered(TaskFilter{TenantID: NewPublicID(), ProtectionPlanIDs: planIDs, LatestPerPlanType: true, Summary: true})
	if err != nil || len(items) != 0 {
		t.Fatalf("foreign tenant sees %d tasks: %v", len(items), err)
	}
}

func TestPostgresStoreListTasksFilteredScopesBeforeLimit(t *testing.T) {
	repo := newTestStore(t)
	tenantA, err := repo.CreateTenant(TenantInput{Name: "A", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	tenantB, err := repo.CreateTenant(TenantInput{Name: "B", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []TaskInput{
		{TenantID: tenantB.ID, Type: "drill", Status: "failed"},
		{TenantID: tenantA.ID, Type: "backup", Status: "failed"},
		{TenantID: tenantA.ID, Type: "drill", Status: "succeeded"},
	} {
		if _, err := repo.CreateTask(input); err != nil {
			t.Fatal(err)
		}
	}
	match, err := repo.CreateTask(TaskInput{TenantID: tenantA.ID, Type: "drill", Status: "failed"})
	if err != nil {
		t.Fatal(err)
	}

	items, err := repo.ListTasksFiltered(TaskFilter{
		TenantID: tenantA.ID,
		Types:    []string{"drill"},
		Statuses: []string{"failed"},
		Limit:    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != match.ID {
		t.Fatalf("items=%v, want only matching tenant/type/status task", items)
	}
}

func TestPostgresStoreTaskSummaryKeepsListFieldsAndGetTaskKeepsFullPayload(t *testing.T) {
	repo := newTestStore(t)
	task, err := repo.CreateTask(TaskInput{
		TenantID: DefaultTenantID,
		Type:     "drill",
		Payload: map[string]any{
			"namespace":         "demo",
			"sourceNamespaces":  []string{"demo", "database"},
			"targetNamespace":   "demo-drill",
			"targetNamespaces":  map[string]any{"demo": "demo-drill"},
			"targetClusterName": "cluster-b",
			"stage":             "restoring",
			"recoveryStages":    []any{map[string]any{"id": "waiting_for_workloads", "status": "running"}},
			"technicalDetails":  map[string]any{"large": true},
			"sizeMetricsV2": map[string]any{
				"logical": map[string]any{"known": true, "totalBytes": int64(1000)},
				"newData": map[string]any{"known": true, "totalBytes": int64(250)},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	items, err := repo.ListTasksFiltered(TaskFilter{TenantID: DefaultTenantID, Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Payload["namespace"] != "demo" || items[0].Payload["stage"] != "restoring" {
		t.Fatalf("summary payload=%v, want list fields", items)
	}
	if items[0].Payload["targetNamespace"] != "demo-drill" || items[0].Payload["targetClusterName"] != "cluster-b" {
		t.Fatalf("summary payload=%v, drill cleanup boundary fields must be retained", items[0].Payload)
	}
	if targets, ok := items[0].Payload["targetNamespaces"].(map[string]any); !ok || targets["demo"] != "demo-drill" {
		t.Fatalf("summary payload=%v, target namespace mapping must be retained", items[0].Payload)
	}
	if sources, ok := items[0].Payload["sourceNamespaces"].([]any); !ok || len(sources) != 2 || sources[1] != "database" {
		t.Fatalf("summary payload=%v, selected source namespaces must be retained", items[0].Payload)
	}
	if _, ok := items[0].Payload["recoveryStages"]; !ok {
		t.Fatalf("summary payload=%v, authoritative recovery stage snapshot must be retained", items[0].Payload)
	}
	if _, ok := items[0].Payload["technicalDetails"]; ok {
		t.Fatalf("summary payload=%v, technical details must be omitted", items[0].Payload)
	}
	metrics, ok := items[0].Payload["sizeMetricsV2"].(map[string]any)
	if !ok || metrics["logical"] == nil || metrics["newData"] == nil {
		t.Fatalf("summary payload=%v, data reuse metrics must be retained", items[0].Payload)
	}

	item, ok, err := repo.GetTask(task.ID)
	if err != nil || !ok {
		t.Fatalf("GetTask: ok=%v err=%v", ok, err)
	}
	if _, ok := item.Payload["technicalDetails"]; !ok {
		t.Fatalf("detail payload=%v, want full technical details", item.Payload)
	}
}

func TestPostgresStoreTaskSummaryPreservesBackupOrigin(t *testing.T) {
	for _, tt := range []struct {
		trigger   string
		scheduled bool
	}{
		{trigger: "scheduled", scheduled: true},
		{trigger: "manual", scheduled: false},
	} {
		t.Run(tt.trigger, func(t *testing.T) {
			repo := newTestStore(t)
			task, err := repo.CreateTask(TaskInput{
				TenantID: DefaultTenantID,
				Type:     "backup",
				Payload: map[string]any{
					"trigger":   tt.trigger,
					"scheduled": tt.scheduled,
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			items, err := repo.ListTasksFiltered(TaskFilter{TenantID: DefaultTenantID, Summary: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != 1 || items[0].ID != task.ID {
				t.Fatalf("summary items=%v, want task %s", items, task.ID)
			}
			if payload := items[0].Payload; payload["trigger"] != tt.trigger || payload["scheduled"] != tt.scheduled {
				t.Fatalf("summary payload=%v, want trigger=%q and scheduled=%t", payload, tt.trigger, tt.scheduled)
			}

			detail, ok, err := repo.GetTask(task.ID)
			if err != nil || !ok {
				t.Fatalf("GetTask: ok=%v err=%v", ok, err)
			}
			if payload := detail.Payload; payload["trigger"] != tt.trigger || payload["scheduled"] != tt.scheduled {
				t.Fatalf("detail payload=%v, want trigger=%q and scheduled=%t", payload, tt.trigger, tt.scheduled)
			}
		})
	}
}

func TestListTaskPageBreaksCreatedAtTiesByDescendingID(t *testing.T) {
	repo := newTestStore(t)
	var ids []string
	for range 3 {
		task, err := repo.CreateTask(TaskInput{TenantID: DefaultTenantID, Type: "backup", Status: "succeeded"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	if _, err := repo.db.Exec(`update tasks set created_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	for offset, id := range ids {
		items, total, err := repo.ListTaskPage(context.Background(), TaskFilter{TenantID: DefaultTenantID, Limit: 1}, offset)
		if err != nil || total != len(ids) || len(items) != 1 || items[0].ID != id {
			t.Fatalf("offset %d: items=%v total=%d err=%v, want task %s", offset, items, total, err, id)
		}
	}
}

func TestDashboardTaskProjectionKeepsHistoryIdentity(t *testing.T) {
	repo := newTestStore(t)
	payload := map[string]any{
		"protectionPlanId": "legacy-plan", "restorePointId": "legacy-point",
		"archivedClusterId": "old-cluster", "archivedAppId": "old-app",
		"archivedProtectionPlanId": "old-plan", "recoveryStages": []string{"large-stage"},
	}
	task, err := repo.CreateTask(TaskInput{TenantID: DefaultTenantID, Type: "backup", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListTasksFiltered(TaskFilter{TenantID: DefaultTenantID, DashboardSummary: true})
	if err != nil || len(items) != 1 || items[0].ID != task.ID {
		t.Fatalf("dashboard tasks = %#v, err = %v", items, err)
	}
	for _, key := range []string{"protectionPlanId", "restorePointId", "archivedClusterId", "archivedAppId", "archivedProtectionPlanId"} {
		if items[0].Payload[key] != payload[key] {
			t.Errorf("%s lost in dashboard summary: %#v", key, items[0].Payload)
		}
	}
	if _, ok := items[0].Payload["recoveryStages"]; ok {
		t.Fatal("dashboard summary exposed unused stage payload")
	}
}
