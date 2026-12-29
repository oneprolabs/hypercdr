package itemoperation

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestOperationProgressTimeoutUsesConfirmedProgress(t *testing.T) {
	start := time.Unix(100, 0)
	created := metav1.NewTime(start)
	status := OperationStatus{Created: &created}
	window := 10 * time.Minute
	for count := int64(1); count <= 8; count++ {
		now := start.Add(time.Duration(count) * 9 * time.Minute)
		if !status.ObserveProgress(count, time.Time{}, now) {
			t.Fatal("actual progress not recorded")
		}
		status.NCompleted = count
		if status.ProgressTimedOut(now, window) {
			t.Fatal("advancing operation was terminated")
		}
	}
	saved := status.DeepCopy()
	if saved.ObserveProgress(saved.NCompleted, time.Time{}, start.Add(75*time.Minute)) {
		t.Fatal("duplicate counter refreshed the inactivity deadline")
	}
	if !saved.ProgressTimedOut(start.Add(82*time.Minute), window) {
		t.Fatal("persisted inactivity baseline did not expire")
	}
}
