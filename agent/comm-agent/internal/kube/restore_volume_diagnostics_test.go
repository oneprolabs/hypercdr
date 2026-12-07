package kube

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func TestRestorePreparationFailurePreservesActualOperationState(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		message     string
		uid         string
		phase       corev1.PodPhase
		wantFailure bool
	}{
		{"storage scheduling rejected", "volume is detached with un-schedulable replicas", "pod-uid", corev1.PodPending, true},
		{"capacity exhausted", "insufficient storage", "pod-uid", corev1.PodPending, true},
		{"ordinary attachment wait", "waiting for external attacher", "pod-uid", corev1.PodPending, false},
		{"old pod event", "insufficient storage", "old-uid", corev1.PodPending, false},
		{"recovered pod", "insufficient storage", "pod-uid", corev1.PodRunning, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			created := metav1.NewTime(time.Now().Add(-time.Second))
			client := dynamicfake.NewSimpleDynamicClient(scheme,
				&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "download", Namespace: "agent", UID: "pod-uid"}, Status: corev1.PodStatus{Phase: scenario.phase}},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "attach", Namespace: "agent", CreationTimestamp: metav1.Now()}, InvolvedObject: corev1.ObjectReference{Name: "download", UID: types.UID(scenario.uid)}, Type: "Warning", Reason: "FailedAttachVolume", Message: scenario.message},
			)
			item := unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "download", "namespace": "agent"}, "status": map[string]any{"phase": "Accepted"}}}
			item.SetCreationTimestamp(created)
			progress := volumeProgressFromItem("DataDownload", item)
			(&DynamicManifestApplier{client: client}).attachRestoreVolumeDiagnostics(context.Background(), item, &progress)
			if (progress.ErrorCode != "") != scenario.wantFailure {
				t.Fatalf("unexpected failure: %#v", progress)
			}
			if progress.Phase != "Accepted" {
				t.Fatalf("diagnostics falsely made operation terminal: %#v", progress)
			}
		})
	}
}

func TestRestoreVolumeDiagnosticsPreservesStorageEvidence(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	client := dynamicfake.NewSimpleDynamicClient(scheme,
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "restore-a", Namespace: "agent"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "ContainerStatusUnknown"}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "restore-a", Namespace: "agent"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv-a"}},
		&corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-a"}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "driver.longhorn.io", VolumeHandle: "volume-a"}}}},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "engine-error", Namespace: "longhorn-system"}, InvolvedObject: corev1.ObjectReference{Name: "volume-a"}, Type: "Warning", Reason: "DetachedUnexpectedly", Message: "engine dead unexpectedly"},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: "longhorn-system"}, InvolvedObject: corev1.ObjectReference{Name: "other-volume"}, Type: "Warning", Reason: "Unrelated", Message: "must not include"},
	)
	applier := &DynamicManifestApplier{client: client}
	item := unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "restore-a", "namespace": "agent"}, "spec": map[string]any{"cancel": true}, "status": map[string]any{"phase": "Accepted", "node": "node-a"}}}
	progress := volumeProgressFromItem("DataDownload", item)
	applier.attachRestoreVolumeDiagnostics(context.Background(), item, &progress)
	joined := strings.Join(progress.Diagnostics, " ")
	for _, evidence := range []string{"ContainerStatusUnknown", "pv-a", "driver.longhorn.io", "DetachedUnexpectedly"} {
		if !strings.Contains(joined, evidence) {
			t.Fatalf("missing %q: %#v", evidence, progress)
		}
	}
	if progress.Node != "node-a" || strings.Contains(joined, "must not include") {
		t.Fatalf("unexpected diagnostics: %#v", progress)
	}
	item.Object["spec"] = map[string]any{}
	progress = volumeProgressFromItem("DataDownload", item)
	applier.attachRestoreVolumeDiagnostics(context.Background(), item, &progress)
	if len(progress.Diagnostics) != 0 {
		t.Fatalf("normal preparation reported errors: %#v", progress)
	}
}

func TestRestorePreparationPVCProvisioningFailure(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		message     string
		uid         types.UID
		phase       corev1.PersistentVolumeClaimPhase
		oldEvent    bool
		wantFailure bool
	}{
		{"missing storage tag", "specified node tag test does not exist", "pvc-uid", corev1.ClaimPending, false, true},
		{"quota", "quota exceeded", "pvc-uid", corev1.ClaimPending, false, true},
		{"permissions", "permission denied", "pvc-uid", corev1.ClaimPending, false, true},
		{"transient network", "rpc error: connection timed out", "pvc-uid", corev1.ClaimPending, false, false},
		{"stale UID", "quota exceeded", "previous-pvc", corev1.ClaimPending, false, false},
		{"stale event", "quota exceeded", "pvc-uid", corev1.ClaimPending, true, false},
		{"recovered claim", "quota exceeded", "pvc-uid", corev1.ClaimBound, false, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			created := metav1.NewTime(time.Now().Add(-time.Second))
			eventTime := metav1.Now()
			if scenario.oldEvent {
				eventTime = metav1.NewTime(created.Add(-time.Minute))
			}
			client := dynamicfake.NewSimpleDynamicClient(scheme,
				&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "download", Namespace: "agent", UID: "pvc-uid"}, Status: corev1.PersistentVolumeClaimStatus{Phase: scenario.phase}},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "provision", Namespace: "agent", CreationTimestamp: eventTime}, InvolvedObject: corev1.ObjectReference{Name: "download", UID: scenario.uid}, Reason: "ProvisioningFailed", Type: "Warning", Message: scenario.message},
			)
			item := unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "download", "namespace": "agent"}, "status": map[string]any{"phase": "Accepted"}}}
			item.SetCreationTimestamp(created)
			progress := volumeProgressFromItem("DataDownload", item)
			(&DynamicManifestApplier{client: client}).attachRestoreVolumeDiagnostics(context.Background(), item, &progress)
			if (progress.ErrorCode != "") != scenario.wantFailure || progress.Phase != "Accepted" {
				t.Fatalf("unexpected progress: %#v", progress)
			}
			if scenario.wantFailure && !strings.Contains(progress.Message, "temporary PVC agent/download") {
				t.Fatalf("missing resource: %s", progress.Message)
			}
		})
	}
}
