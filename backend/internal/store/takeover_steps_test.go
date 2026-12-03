package store

import (
	"errors"
	"testing"
)

func TestTakeoverStepsRequireOrderAndPreserveEvidence(t *testing.T) {
	repo := newTestStore(t)
	task, err := repo.CreateTask(TaskInput{Type: "takeover", Status: "succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"traffic_switch", "source_isolation", "unknown"} {
		if _, err := repo.ConfirmTakeoverStep(task.ID, task.TenantID, "operator", step); !errors.Is(err, ErrTakeoverNotConfirmable) {
			t.Fatalf("out of order step accepted: %s %v", step, err)
		}
	}
	for _, step := range takeoverSteps {
		first, err := repo.ConfirmTakeoverStep(task.ID, task.TenantID, "operator-one", step)
		if err != nil {
			t.Fatal(err)
		}
		second, err := repo.ConfirmTakeoverStep(task.ID, task.TenantID, "operator-two", step)
		if err != nil || second != first || first.ConfirmedAt.IsZero() {
			t.Fatalf("lost evidence: %+v %+v %v", first, second, err)
		}
	}
	steps, err := repo.GetTakeoverSteps(task.ID, task.TenantID)
	if err != nil || len(steps) != 3 {
		t.Fatalf("missing persisted steps: %+v %v", steps, err)
	}
	other, err := repo.CreateTenant(TenantInput{Name: "Other steps", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if steps, err := repo.GetTakeoverSteps(task.ID, other.ID); err != nil || len(steps) != 0 {
		t.Fatal("cross tenant evidence visible")
	}
	if _, err := repo.ConfirmTakeoverStep(task.ID, other.ID, "operator", "business_validation"); !errors.Is(err, ErrTakeoverNotConfirmable) {
		t.Fatal("cross tenant mutation allowed")
	}
	for _, kind := range []string{"drill", "restore", "takeover"} {
		status := "succeeded"
		if kind == "takeover" {
			status = "running"
		}
		invalid, err := repo.CreateTask(TaskInput{Type: kind, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ConfirmTakeoverStep(invalid.ID, invalid.TenantID, "operator", "business_validation"); !errors.Is(err, ErrTakeoverNotConfirmable) {
			t.Fatal("invalid task accepted")
		}
	}
}
