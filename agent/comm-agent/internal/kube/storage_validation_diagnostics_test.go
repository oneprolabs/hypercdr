package kube

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestStorageValidationProbeFailureReportsContainerError(t *testing.T) {
	pod := &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
		Name: "probe",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1,
			Reason:   "Error",
			Message:  "open /data/hypercdr-storage-validation-proof: permission denied\n",
		}},
	}}}}
	want := "probe container exited with code 1 (Error): open /data/hypercdr-storage-validation-proof: permission denied"
	if got := storageValidationProbeFailure(pod).Error(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestStorageValidationProbeTimeoutReportsMountWarning(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "validation", Name: "restored", UID: "pod-uid"},
		Status:     corev1.PodStatus{Phase: corev1.PodPending},
	}
	reader := &KubernetesClusterReader{clientset: fake.NewSimpleClientset(&corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: pod.Namespace, Name: "mount-warning"},
		InvolvedObject: corev1.ObjectReference{UID: pod.UID},
		Type:           corev1.EventTypeWarning,
		Reason:         "FailedMount",
		Message:        "snapshot volume could not be mounted",
		LastTimestamp:  metav1.NewTime(time.Now()),
	})}
	err := reader.storageValidationProbeTimeout(pod, context.DeadlineExceeded)
	if want := "probe pod restored (Pending): FailedMount: snapshot volume could not be mounted: context deadline exceeded"; !errors.Is(err, context.DeadlineExceeded) || err.Error() != want {
		t.Fatalf("got %q, want %q", err, want)
	}
}
