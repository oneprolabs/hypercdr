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

func TestExistingBackupStorageClassMatchesSourceProvisionerOrDriverAndDeletePolicy(t *testing.T) {
	const driver = "driver.longhorn.io"
	source := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "longhorn"}, Provisioner: driver}
	class := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "longhorn-backup", UID: "backup-id"}, Provisioner: driver}
	if !eligibleExistingSnapshotClass(class, source, driver) {
		t.Fatal("same-driver backup class was rejected")
	}
	everestSource := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "cce-disk"}, Provisioner: "everest-csi-provisioner"}
	everestBackup := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "cce-backup", UID: "cce-backup-id"}, Provisioner: everestSource.Provisioner}
	if !eligibleExistingSnapshotClass(everestBackup, everestSource, "disk.csi.everest.io") {
		t.Fatal("same-provisioner Everest backup class was rejected")
	}
	everestBackup.Provisioner = "disk.csi.everest.io"
	if !eligibleExistingSnapshotClass(everestBackup, everestSource, "disk.csi.everest.io") {
		t.Fatal("backup class named for the actual CSI driver was rejected")
	}
	class.Provisioner = "cephfs.csi.ceph.com"
	if eligibleExistingSnapshotClass(class, source, driver) {
		t.Fatal("CephFS was accepted for a Longhorn volume")
	}
	class.Provisioner = driver
	retain := corev1.PersistentVolumeReclaimRetain
	class.ReclaimPolicy = &retain
	if eligibleExistingSnapshotClass(class, source, driver) {
		t.Fatal("Retain reclaim policy would leave a test volume behind")
	}
}

func TestNamedBackupStorageClassCopiesConfigurationAndLeavesBusinessClassIntact(t *testing.T) {
	source := &storagev1.StorageClass{
		ObjectMeta:  metav1.ObjectMeta{Name: "longhorn", UID: "source-uid", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}},
		Provisioner: "driver.longhorn.io", Parameters: map[string]string{"numberOfReplicas": "3"},
	}
	client := fake.NewSimpleClientset(source)
	reader := NewKubernetesClusterReaderWithClients(client, nil, nil)
	result, err := reader.prepareSnapshotTemporaryStorage(context.Background(), source, map[string]string{"numberOfReplicas": "1"}, "longhorn-backup")
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "longhorn-backup" || result.Parameters["numberOfReplicas"] != "1" || result.Provisioner != source.Provisioner || len(result.Annotations) != 0 || source.Parameters["numberOfReplicas"] != "3" {
		t.Fatalf("unexpected source or copied class: source=%+v copied=%+v", source, result)
	}
	if _, err := reader.prepareSnapshotTemporaryStorage(context.Background(), source, map[string]string{"numberOfReplicas": "2"}, "longhorn-backup"); err == nil {
		t.Fatal("existing class with different parameters must not be overwritten")
	}
}

func TestBackupStorageTemplateKeepsBusinessOwnership(t *testing.T) {
	source := &storagev1.StorageClass{
		ObjectMeta:  metav1.ObjectMeta{Name: "business", UID: "business-uid"},
		Provisioner: "driver.longhorn.io",
	}
	template := source.DeepCopy()
	template.Name, template.UID = "template", "template-uid"
	template.MountOptions = []string{"discard"}
	reader := NewKubernetesClusterReaderWithClients(fake.NewSimpleClientset(source, template), nil, nil)
	result, err := reader.prepareSnapshotTemporaryStorageFrom(context.Background(), source, template, map[string]string{"numberOfReplicas": "1"}, "backup")
	if err != nil {
		t.Fatal(err)
	}
	if result.Labels[temporarySnapshotSourceLabel] != string(source.UID) || len(result.MountOptions) != 1 || result.MountOptions[0] != "discard" {
		t.Fatalf("template settings or business ownership lost: %+v", result)
	}
}
