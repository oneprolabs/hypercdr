package kube

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSnapshotStorageUsesBoundEverestDriver(t *testing.T) {
	storageClass := "cce-disk"
	claim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "app", UID: "claim-uid"},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "volume", StorageClassName: &storageClass},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	pv := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "volume"},
		Spec: corev1.PersistentVolumeSpec{
			ClaimRef:               &corev1.ObjectReference{Name: "data", Namespace: "app", UID: claim.UID},
			StorageClassName:       storageClass,
			PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "disk.csi.everest.io"}},
		},
	}
	class := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: storageClass}, Provisioner: "everest-csi-provisioner"}
	reader := NewKubernetesClusterReaderWithClients(fake.NewSimpleClientset(claim, pv, class), nil, nil)
	driver, err := reader.boundSnapshotDriver(context.Background(), claim.Namespace, claim.Name, storageClass)
	if err != nil || driver != "disk.csi.everest.io" {
		t.Fatalf("bound driver = %q, %v", driver, err)
	}
	pv.Spec.ClaimRef.UID = "previous-pvc"
	reader = NewKubernetesClusterReaderWithClients(fake.NewSimpleClientset(claim, pv, class), nil, nil)
	if _, err := reader.boundSnapshotDriver(context.Background(), claim.Namespace, claim.Name, storageClass); err == nil {
		t.Fatal("stale claim reference was accepted")
	}
}

func TestSnapshotStorageFingerprintOnlyChangesWithRelevantConfiguration(t *testing.T) {
	class := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "disk", UID: "disk-id"}, Provisioner: "provisioner", Parameters: map[string]string{"type": "ssd"}}
	snapshot := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "daily", "uid": "snap-id"},
		"driver":   "driver", "deletionPolicy": "Delete", "parameters": map[string]any{"type": "fast"},
	}}
	fingerprint, err := snapshotStorageFingerprint(class, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name     string
		change   func(*storagev1.StorageClass, *unstructured.Unstructured)
		wantSame bool
	}{
		{"metadata version", func(sc *storagev1.StorageClass, snap *unstructured.Unstructured) {
			sc.ResourceVersion = "2"
			snap.SetResourceVersion("3")
		}, true},
		{"replacement class", func(_ *storagev1.StorageClass, snap *unstructured.Unstructured) { snap.SetUID("replacement") }, false},
		{"updated parameters", func(sc *storagev1.StorageClass, _ *unstructured.Unstructured) { sc.Parameters["type"] = "hdd" }, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			sc, snap := class.DeepCopy(), snapshot.DeepCopy()
			scenario.change(sc, snap)
			got, err := snapshotStorageFingerprint(sc, snap)
			if err != nil || (got == fingerprint) != scenario.wantSame {
				t.Fatalf("fingerprint = %q, %v", got, err)
			}
		})
	}
}
