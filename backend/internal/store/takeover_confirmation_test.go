package store

import (
	"errors"
	"testing"
)

func TestTakeoverConfirmationPersistsOriginalActorAndRejectsInvalidTasks(t *testing.T) {
	repo := newTestStore(t)
	for _, scenario := range []struct {
		kind, status string
		valid        bool
	}{
		{"takeover", "succeeded", true},
		{"takeover", "running", false},
		{"takeover", "failed", false},
		{"drill", "succeeded", false},
		{"restore", "succeeded", false},
	} {
		t.Run(scenario.kind+"-"+scenario.status, func(t *testing.T) {
			task, err := repo.CreateTask(TaskInput{Type: scenario.kind, Status: scenario.status})
			if err != nil {
				t.Fatal(err)
			}
			if scenario.valid {
				current, _, err := repo.GetTask(task.ID)
				if err != nil || current.Payload["takeoverLifecycle"].(map[string]any)["state"] != "awaiting_confirmation" {
					t.Fatalf("successful restore implied handover: %+v %v", current.Payload, err)
				}
				if _, err := repo.ConfirmTakeover(task.ID, task.TenantID, "operator-one"); !errors.Is(err, ErrTakeoverNotConfirmable) {
					t.Fatal("incomplete handover accepted")
				}
				for _, step := range takeoverSteps {
					if _, err := repo.ConfirmTakeoverStep(task.ID, task.TenantID, "operator-one", step); err != nil {
						t.Fatal(err)
					}
				}
			}
			first, err := repo.ConfirmTakeover(task.ID, task.TenantID, "operator-one")
			if !scenario.valid {
				if !errors.Is(err, ErrTakeoverNotConfirmable) {
					t.Fatalf("invalid confirmation accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			second, err := repo.ConfirmTakeover(task.ID, task.TenantID, "operator-two")
			if err != nil || first.ConfirmedBy != "operator-one" || second != first {
				t.Fatalf("idempotency lost: %+v %+v %v", first, second, err)
			}
			items, err := repo.ListTasksFiltered(TaskFilter{TenantID: task.TenantID, Types: []string{"takeover"}, Summary: true})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, item := range items {
				if item.ID == task.ID {
					found = item.Payload["takeoverLifecycle"].(map[string]any)["state"] == "taken_over"
				}
			}
			if !found {
				t.Fatal("summary lost persisted handover state")
			}
			other, err := repo.CreateTenant(TenantInput{Name: "Other", Status: "active"})
			if err != nil {
				t.Fatal(err)
			}
			if _, found, err := repo.GetTakeoverConfirmation(task.ID, other.ID); err != nil || found {
				t.Fatalf("cross-tenant confirmation visible: %v %v", found, err)
			}
			if _, err := repo.ConfirmTakeover(task.ID, other.ID, "intruder"); !errors.Is(err, ErrTakeoverNotConfirmable) {
				t.Fatalf("cross-tenant mutation allowed: %v", err)
			}
		})
	}
}
