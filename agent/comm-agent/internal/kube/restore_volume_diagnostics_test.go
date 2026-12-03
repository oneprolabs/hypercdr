package kube

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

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
