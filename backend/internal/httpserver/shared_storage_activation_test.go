package httpserver

import (
	"log/slog"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
)

func sharedStorageFixture(t *testing.T) (*Router, *store.PostgresStore, store.StorageRepository, []store.ProtectionPlan) {
	t.Helper()
	repo := newTestStore(t)
	clusterID := seedSchedulerCluster(t, repo)
	storage, err := repo.CreateStorageRepository(store.StorageRepositoryInput{Name: "shared", Type: "s3", Endpoint: "http://minio:9000", Bucket: "bucket"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.UpsertClusterStorageBinding(store.ClusterStorageBindingInput{ClusterID: clusterID, StorageRepoID: storage.ID, SourceClusterID: clusterID, BSLName: storageDomainBSLName(storage, clusterID), ObjectPrefix: storageDomainPrefix(storage.TenantID, clusterID), Status: "configuring", RepoUpdatedAt: storage.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	var plans []store.ProtectionPlan
	for _, name := range []string{"first", "second"} {
		app := seedSchedulerApplication(t, repo, clusterID, name)
		p, err := repo.CreateProtectionPlan(store.ProtectionPlanInput{SourceClusterID: clusterID, AppID: app.ID, StorageRepoID: storage.ID, Status: "activating_storage"})
		if err != nil {
			t.Fatal(err)
		}
		plans = append(plans, p)
	}
	return &Router{store: repo, logger: slog.Default(), hub: newSessionHub()}, repo, storage, plans
}

func TestSharedStorageActivationSchedulerRecoversWaitingPlans(t *testing.T) {
	r, repo, storage, plans := sharedStorageFixture(t)
	// First plan owns the task; the second plan has no task, as in independent
	// namespace registration. No page requests or completion callback are needed.
	task, err := repo.CreateTask(store.TaskInput{ClusterID: plans[0].SourceClusterID, ProtectionPlanID: plans[0].ID, Type: "storage-sync", Status: "succeeded", Payload: map[string]any{"repositoryId": storage.ID, "activationRole": "source", "activationAttempt": "first"}})
	if err != nil {
		t.Fatal(err)
	}
	r.runSchedulerTick(time.Now().UTC())
	p, _, _ := repo.GetProtectionPlan(plans[1].ID)
	if p.Status != "activating_storage" {
		t.Fatalf("advanced before storage ready: %s", p.Status)
	}
	_, _, err = repo.UpdateClusterStorageBindingStatus(store.ClusterStorageBindingStatusInput{ClusterID: plans[0].SourceClusterID, StorageRepoID: storage.ID, SourceClusterID: plans[0].SourceClusterID, Status: "ready", LastSyncedAt: time.Now().UTC(), LastSuccessAt: time.Now().UTC(), RepoUpdatedAt: storage.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	// A new Router simulates a restart: all recovery state is persisted.
	r = &Router{store: repo, logger: slog.Default(), hub: newSessionHub()}
	for i := 0; i < 2; i++ {
		r.runSchedulerTick(time.Now().UTC())
	}
	for _, plan := range plans {
		p, _, _ := repo.GetProtectionPlan(plan.ID)
		if p.Status != "active" {
			t.Fatalf("plan %s stuck: %s", p.ID, p.Status)
		}
	}
	tasks, _ := repo.ListTasks(plans[0].SourceClusterID)
	if len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("duplicate tasks: %+v", tasks)
	}
}

func TestSharedStorageActivationFailureAndTimeout(t *testing.T) {
	for _, scenario := range []string{"failed", "timeout", "running", "stale-ready"} {
		t.Run(scenario, func(t *testing.T) {
			r, repo, storage, plans := sharedStorageFixture(t)
			plan := plans[1]
			plan.UpdatedAt = time.Now().UTC().Add(-time.Hour)
			if scenario == "failed" {
				_, _, err := repo.UpdateClusterStorageBindingStatus(store.ClusterStorageBindingStatusInput{ClusterID: plan.SourceClusterID, StorageRepoID: storage.ID, SourceClusterID: plan.SourceClusterID, Status: "failed", LastSyncedAt: time.Now().UTC(), LastErrorCode: "BSL_UNAVAILABLE", LastErrorMessage: "object storage access denied", RepoUpdatedAt: storage.UpdatedAt})
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "stale-ready" {
				_, _, err := repo.UpdateClusterStorageBindingStatus(store.ClusterStorageBindingStatusInput{ClusterID: plan.SourceClusterID, StorageRepoID: storage.ID, SourceClusterID: plan.SourceClusterID, Status: "ready", LastSyncedAt: storage.UpdatedAt.Add(-time.Hour), LastSuccessAt: storage.UpdatedAt.Add(-time.Hour), RepoUpdatedAt: storage.UpdatedAt})
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "running" {
				_, err := repo.CreateTask(store.TaskInput{ClusterID: plan.SourceClusterID, ProtectionPlanID: plans[0].ID, Type: "storage-sync", Status: "running", Payload: map[string]any{"repositoryId": storage.ID, "sourceClusterId": plan.SourceClusterID}})
				if err != nil {
					t.Fatal(err)
				}
			}
			tasks, _ := repo.ListTasks("")
			r.reconcileSharedProtectionPlanStorage(plan, tasks)
			current, _, _ := repo.GetProtectionPlan(plan.ID)
			if scenario == "running" {
				if current.Status != "activating_storage" {
					t.Fatalf("active shared task was ignored: %s", current.Status)
				}
				return
			}
			if current.Status != "storage_failed" {
				t.Fatalf("wait did not terminate: %s", current.Status)
			}
			tasks, _ = repo.ListTasks("")
			if len(tasks) != 1 || tasks[0].Status != "failed" || tasks[0].ErrorMessage == "" || tasks[0].CompletedAt.IsZero() {
				t.Fatalf("failure details missing: %+v", tasks)
			}
			if scenario == "failed" && tasks[0].ErrorMessage != "object storage access denied" {
				t.Fatalf("lost original error: %s", tasks[0].ErrorMessage)
			}
			r.reconcileProtectionPlanActivationStates("")
			again, _ := repo.ListTasks("")
			count := 0
			for _, task := range again {
				if task.ProtectionPlanID == plan.ID {
					count++
				}
			}
			if count != 1 {
				t.Fatal("duplicate failure record")
			}
		})
	}
}

func TestSharedStorageActivationWithTargetTaskAndSchedule(t *testing.T) {
	r, repo, storage, plans := sharedStorageFixture(t)
	policy, err := repo.CreatePolicy(store.PolicyInput{Name: "hourly", ScheduleType: "interval", IntervalValue: 1, IntervalUnit: "hour", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	app := seedSchedulerApplication(t, repo, plans[0].SourceClusterID, "scheduled")
	scheduled, err := repo.CreateProtectionPlan(store.ProtectionPlanInput{SourceClusterID: plans[0].SourceClusterID, AppID: app.ID, StorageRepoID: storage.ID, PolicyID: policy.ID, Status: "activating_storage"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CreateTask(store.TaskInput{ClusterID: scheduled.SourceClusterID, ProtectionPlanID: scheduled.ID, Type: "storage-sync", Status: "succeeded", Payload: map[string]any{"repositoryId": storage.ID, "activationAttempt": "target-only", "activationRole": "target"}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = repo.UpdateClusterStorageBindingStatus(store.ClusterStorageBindingStatusInput{ClusterID: scheduled.SourceClusterID, StorageRepoID: storage.ID, SourceClusterID: scheduled.SourceClusterID, Status: "ready", LastSyncedAt: time.Now().UTC(), LastSuccessAt: time.Now().UTC(), RepoUpdatedAt: storage.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	r.reconcileProtectionPlanActivationStates("")
	plan, _, _ := repo.GetProtectionPlan(scheduled.ID)
	schedule, found, err := repo.GetProtectionPlanSchedule(scheduled.ID)
	if err != nil || !found || !schedule.Enabled || plan.Status != "active" {
		t.Fatalf("schedule activation missing: plan=%s schedule=%+v %v", plan.Status, schedule, err)
	}
	r.reconcileProtectionPlanActivationStates("")
	after, _, _ := repo.GetProtectionPlanSchedule(scheduled.ID)
	if !after.NextFireAt.Equal(schedule.NextFireAt) {
		t.Fatal("repeated scan reset schedule")
	}
	tasks, _ := repo.ListTasks(scheduled.SourceClusterID)
	if len(tasks) != 1 {
		t.Fatal("duplicate task created")
	}
}
