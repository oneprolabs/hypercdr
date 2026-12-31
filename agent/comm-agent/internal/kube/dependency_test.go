package kube

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"testing"
)

func TestReferencedDependenciesReadsPodTemplateReferences(t *testing.T) {
	item := unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"volumes": []any{
				map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "mysql-data"}},
				map[string]any{"configMap": map[string]any{"name": "mysql-init"}},
			},
			"serviceAccountName": "mysql",
			"containers":         []any{map[string]any{"envFrom": []any{map[string]any{"secretRef": map[string]any{"name": "mysql-secret"}}}}},
		}}},
	}}
	refs := referencedDependencies(item)
	got := map[string]bool{}
	for _, ref := range refs {
		got[ref.Kind+"/"+ref.Name] = true
	}
	for _, want := range []string{"PersistentVolumeClaim/mysql-data", "ConfigMap/mysql-init", "ServiceAccount/mysql", "Secret/mysql-secret"} {
		if !got[want] {
			t.Fatalf("missing dependency %s in %#v", want, refs)
		}
	}
}
