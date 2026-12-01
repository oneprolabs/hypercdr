package kube

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestStorageValidationInventoryIncludesUnusedAndSeparatesUsage(t *testing.T) {
	className := "business"
	client := fake.NewSimpleClientset(
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "unused"}, Provisioner: "unknown.csi"},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: className}, Provisioner: "driver.longhorn.io"},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "app"}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &className}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: "hypercdr-agent"}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &className}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: "probe", Labels: map[string]string{"hypercdr.io/storage-validation": "test"}}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &className}},
	)
	reader := NewKubernetesClusterReaderWithClients(client, nil, nil)
	items, err := reader.ReadStorageValidationClasses(context.Background(), "hypercdr-agent")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Usage != "business" || items[0].BusinessPVCs != 1 || items[0].SystemPVCs != 1 || len(items[0].Namespaces) != 2 || items[1].Usage != "unused" || items[1].Verification != "unverified" {
		t.Fatalf("unexpected inventory: %+v", items)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() != "list" {
			t.Fatalf("discovery modified cluster: %+v", action)
		}
	}
}
