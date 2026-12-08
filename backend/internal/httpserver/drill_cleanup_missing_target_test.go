package httpserver

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
)

func TestDrillCleanupMissingTargetCompletesWithWarning(t *testing.T) {
	repo := newTestStore(t)
	plan := testTenantPlan(t, repo, store.DefaultTenantID)
	drill, err := repo.CreateTask(store.TaskInput{ProtectionPlanID: plan.ID, Type: "drill", Status: "failed", Payload: map[string]any{"targetNamespace": "old-drill"}})
	if err != nil {
		t.Fatal(err)
	}
	router := &Router{store: repo, logger: slog.Default(), hub: newSessionHub()}
	var firstID string
	for attempt := 0; attempt < 2; attempt++ {
		req := httptest.NewRequest("POST", "/api/v1/tasks/"+drill.ID+"/cleanup-drill", nil)
		req.SetPathValue("id", drill.ID)
		w := httptest.NewRecorder()
		router.cleanupDrillTask(w, req)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var result struct {
			Task    store.Task `json:"task"`
			Warning string     `json:"warning"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Task.Status != "succeeded" || result.Task.ClusterID != "" || result.Task.ErrorCode != "CLEANUP_TARGET_CLUSTER_MISSING" || result.Warning == "" || result.Task.CompletedAt.IsZero() {
			t.Fatalf("unexpected cleanup: %#v", result)
		}
		if attempt == 0 {
			firstID = result.Task.ID
		} else if result.Task.ID != firstID {
			t.Fatal("repeat request created another cleanup")
		}
	}
	// A current plan target must not be substituted for the archived identity.
	if tasks, err := repo.ListTasks(plan.TargetClusterID); err != nil || len(tasks) != 0 {
		t.Fatalf("unexpected task on current target: %v %v", tasks, err)
	}
	current, _, _ := repo.GetProtectionPlan(plan.ID)
	if current.Status != plan.Status {
		t.Fatal("Drill cleanup altered the DR configuration")
	}
}

func TestOrphanedDrillCleanupReconcilesWithoutWaitingForTimeout(t *testing.T) {
	repo := newTestStore(t)
	plan := testTenantPlan(t, repo, store.DefaultTenantID)
	orphan, err := repo.CreateTask(store.TaskInput{ProtectionPlanID: plan.ID, Type: "protection-cleanup", Status: "queued", Payload: map[string]any{"cleanupMode": "drill", "drillTaskId": store.NewPublicID(), "drillNamespaces": []string{"old"}}})
	if err != nil {
		t.Fatal(err)
	}
	drill, err := repo.CreateTask(store.TaskInput{ClusterID: plan.TargetClusterID, ProtectionPlanID: plan.ID, Type: "drill", Status: "failed", Payload: map[string]any{"targetNamespace": "other"}})
	if err != nil {
		t.Fatal(err)
	}
	recordTestRecoveryOwnership(t, repo, drill, "other")
	online, err := repo.CreateTask(store.TaskInput{ClusterID: plan.TargetClusterID, ProtectionPlanID: plan.ID, Type: "protection-cleanup", Status: "queued", Payload: map[string]any{"cleanupMode": "drill", "drillTaskId": drill.ID, "drillNamespaces": []string{"other"}}})
	if err != nil {
		t.Fatal(err)
	}
	router := &Router{store: repo, logger: slog.Default(), hub: newSessionHub()}
	router.reconcileAbandonedMaintenanceTasks(time.Now())
	ended, _, _ := repo.GetTask(orphan.ID)
	untouched, _, _ := repo.GetTask(online.ID)
	if ended.Status != "succeeded" || ended.ErrorCode != "CLEANUP_TARGET_CLUSTER_MISSING" {
		t.Fatalf("orphan not completed: %#v", ended)
	}
	if untouched.Status != "queued" {
		t.Fatal("offline but registered cluster must not be treated as deleted")
	}
}

func TestDRConfigurationCleanupIgnoresDrillCleanupOutcome(t *testing.T) {
	repo := newTestStore(t)
	plan := testTenantPlan(t, repo, store.DefaultTenantID)
	_, err := repo.CreateTask(store.TaskInput{ProtectionPlanID: plan.ID, Type: "protection-cleanup", Status: "cancelled", Payload: map[string]any{"cleanupMode": "drill", "drillTaskId": store.NewPublicID(), "drillNamespaces": []string{"old"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CreateTask(store.TaskInput{ClusterID: plan.SourceClusterID, ProtectionPlanID: plan.ID, Type: "protection-cleanup", Status: "running", Payload: map[string]any{"cleanupMode": "source"}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = repo.UpdateProtectionPlanStatus(plan.ID, "cleanup_running")
	if err != nil {
		t.Fatal(err)
	}
	router := &Router{store: repo, logger: slog.Default(), hub: newSessionHub()}
	router.reconcileProtectionCleanupPlans(time.Now())
	current, _, _ := repo.GetProtectionPlan(plan.ID)
	if current.Status != "cleanup_running" {
		t.Fatalf("Drill cancellation contaminated DR config cleanup: %s", current.Status)
	}
}

func TestDRCleanupCompletionCannotUseDrillCleanupAsSource(t *testing.T) {
	for _, sourceStatus := range []string{"running", "succeeded"} {
		t.Run(sourceStatus, func(t *testing.T) {
			repo := newTestStore(t)
			plan := testTenantPlan(t, repo, store.DefaultTenantID)
			for _, item := range []struct{ cluster, mode, status string }{{plan.SourceClusterID, "source", sourceStatus}, {plan.TargetClusterID, "target", "succeeded"}, {"", "drill", map[string]string{"running": "succeeded", "succeeded": "cancelled"}[sourceStatus]}} {
				_, err := repo.CreateTask(store.TaskInput{ClusterID: item.cluster, ProtectionPlanID: plan.ID, Type: "protection-cleanup", Status: item.status, Payload: map[string]any{"cleanupMode": item.mode, "drillTaskId": store.NewPublicID(), "drillNamespaces": []string{"old"}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			router := &Router{store: repo, logger: slog.Default(), hub: newSessionHub()}
			done, err := router.protectionCleanupTasksComplete(plan, "")
			if err != nil {
				t.Fatal(err)
			}
			if done != (sourceStatus == "succeeded") {
				t.Fatalf("source=%s complete=%v", sourceStatus, done)
			}
		})
	}
}

type unavailableCleanupClusterStore struct{ store.Store }

func (s unavailableCleanupClusterStore) ListClusters() ([]store.Cluster, error) {
	return nil, fmt.Errorf("cluster lookup unavailable")
}
func TestDrillCleanupClusterLookupFailureIsNotAbsence(t *testing.T) {
	repo := newTestStore(t)
	plan := testTenantPlan(t, repo, store.DefaultTenantID)
	drill, err := repo.CreateTask(store.TaskInput{ClusterID: plan.TargetClusterID, ProtectionPlanID: plan.ID, Type: "drill", Status: "failed", Payload: map[string]any{"targetNamespace": "target"}})
	if err != nil {
		t.Fatal(err)
	}
	router := &Router{store: unavailableCleanupClusterStore{repo}, logger: slog.Default(), hub: newSessionHub()}
	req := httptest.NewRequest("POST", "/api/v1/tasks/"+drill.ID+"/cleanup-drill", nil)
	req.SetPathValue("id", drill.ID)
	w := httptest.NewRecorder()
	router.cleanupDrillTask(w, req)
	if w.Code != 503 {
		t.Fatalf("lookup failure mistaken for missing target: %d %s", w.Code, w.Body.String())
	}
	tasks, err := repo.ListTasks(plan.TargetClusterID)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.Type == "protection-cleanup" {
			t.Fatal("lookup failure must not create a successful cleanup")
		}
	}
}
