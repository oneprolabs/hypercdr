package wsclient

import (
	"strings"
	"testing"
	"time"

	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

func TestDrillSchedulingRequiresContinuousHardConflict(t *testing.T) {
	now := time.Now()
	pod := kube.ReadinessObject{Kind: "Pod", UID: "pod-uid", Name: "mysql-0", Namespace: "drill", Reason: "Unschedulable", Message: "pod has unbound immediate PersistentVolumeClaims"}
	observed, failure := observeDrillSchedulingBlockers([]kube.ReadinessObject{pod}, nil, now)
	if len(observed) != 0 || failure != "" {
		t.Fatal("PVC binding was classified as a hard conflict")
	}
	pod.Message = "1 node(s) had untolerated taint(s), 2 node(s) didn't match pod anti-affinity rules"
	observed, failure = observeDrillSchedulingBlockers([]kube.ReadinessObject{pod}, nil, now)
	if failure != "" {
		t.Fatal("first observation failed immediately")
	}
	if _, failure := observeDrillSchedulingBlockers([]kube.ReadinessObject{pod}, observed, now.Add(59*time.Second)); failure != "" {
		t.Fatal("hard conflict failed before the grace period")
	}
	if _, failure := observeDrillSchedulingBlockers([]kube.ReadinessObject{pod}, observed, now.Add(time.Minute)); !strings.Contains(failure, "drill/mysql-0") || !strings.Contains(failure, pod.Message) {
		t.Fatalf("missing scheduler evidence: %q", failure)
	}
	pod.UID = "replacement"
	if _, failure := observeDrillSchedulingBlockers([]kube.ReadinessObject{pod}, observed, now.Add(time.Minute)); failure != "" {
		t.Fatal("replacement pod inherited the old pod's conflict age")
	}
	if recoveryFailureStageStatus("waiting_for_workloads", "RESTORE_WORKLOAD_UNSCHEDULABLE") != "failed" ||
		recoveryFailureStageStatus("preparing_restore", "RESTORE_READINESS_TIMEOUT") != "succeeded" {
		t.Fatal("workload failure assigned to the wrong recovery stage")
	}
}

func TestDrillWithoutDeadlineRemainsCancellable(t *testing.T) {
	client := &Client{}
	task := protocol.TaskDispatchPayload{TaskID: "drill", Type: "drill"}
	client.runAbortableTask(task, func() {
		ctx := client.taskContext(task)
		if _, ok := ctx.Deadline(); ok {
			t.Fatal("drill has an overall timeout")
		}
		client.taskRuns[task.TaskID].cancel()
		if client.waitTaskDelay(task, time.Hour) {
			t.Fatal("cancel did not interrupt the poll wait")
		}
	})
}
