package kube

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestStorageValidationRecoveryCleansOnlyItsOwnRun(t *testing.T) {
	owned := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "hcdr-storage-validation-owned", UID: "owned", Labels: map[string]string{"hypercdr.io/storage-validation": "owned"}, Annotations: map[string]string{"hypercdr.io/storage-validation-run": "run"}}}
	foreign := owned.DeepCopy()
	foreign.Name = "hcdr-storage-validation-foreign"
	foreign.UID = "foreign"
	foreign.Annotations["hypercdr.io/storage-validation-run"] = "other"
	business := owned.DeepCopy()
	business.Name = "business"
	client := fake.NewSimpleClientset(owned, foreign, business)
	reader := NewKubernetesClusterReaderWithClients(client, nil, nil)
	if err := reader.CleanupStorageValidationRun(context.Background(), "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Namespaces().Get(context.Background(), owned.Name, metav1.GetOptions{}); err == nil {
		t.Fatal("owned namespace not cleaned")
	}
	for _, name := range []string{foreign.Name, business.Name} {
		if _, err := client.CoreV1().Namespaces().Get(context.Background(), name, metav1.GetOptions{}); err != nil {
			t.Fatalf("foreign namespace touched: %s", name)
		}
	}
}
