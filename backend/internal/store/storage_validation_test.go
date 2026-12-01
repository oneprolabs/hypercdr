package store

import (
	"errors"
	"sync"
	"testing"
)

func TestStorageValidationAdmissionIsAtomicAndRetryable(t *testing.T) {
	repo, plan := quotaFixture(t, 3)
	var workers sync.WaitGroup
	results := make(chan error, 8)
	created := make(chan Task, 8)
	for index := 0; index < 8; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			task, err := repo.CreateTask(TaskInput{ClusterID: plan.SourceClusterID, Type: "storage-validation", Status: "queued"})
			results <- err
			if err == nil {
				created <- task
			}
		}()
	}
	workers.Wait()
	close(results)
	close(created)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrStorageValidationBusy) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("admitted %d simultaneous tests", successes)
	}
	task := <-created
	if _, _, err := repo.UpdateTaskStatus(TaskStatusInput{TaskID: task.ID, Status: "failed", MarkDone: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateTask(TaskInput{ClusterID: plan.SourceClusterID, Type: "storage-validation"}); err != nil {
		t.Fatalf("retry rejected: %v", err)
	}
}
