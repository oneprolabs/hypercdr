package kube

import (
	"context"
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestStorageValidationLifecycleAndOwnedCleanup(t *testing.T) {
	for _, scenario := range []string{"passed", "source-only", "verify-failed", "snapshot-failed", "cleanup-failed", "namespace-collision"} {
		t.Run(scenario, func(t *testing.T) {
			client := fake.NewSimpleClientset(
				&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "source"}, Provisioner: "generic.csi"},
				&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "temporary"}, Provisioner: "generic.csi"},
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "node-agent-config", Namespace: "hypercdr-agent"}, Data: map[string]string{"node-agent-config.json": `{"backupPVC":{"source":{"storageClass":"temporary","readOnly":true}}}`}},
			)
			client.PrependReactor("create", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
				if scenario == "namespace-collision" {
					return true, nil, fmt.Errorf("already exists")
				}
				namespace := action.(clienttesting.CreateAction).GetObject().(*corev1.Namespace)
				namespace.UID = "owned-namespace"
				return false, nil, nil
			})
			client.PrependReactor("get", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
				name := action.(clienttesting.GetAction).GetName()
				phase := corev1.PodSucceeded
				if name == "restored" && scenario == "verify-failed" {
					phase = corev1.PodFailed
				}
				return true, &corev1.Pod{Status: corev1.PodStatus{Phase: phase, Reason: "test"}}, nil
			})
			client.PrependReactor("delete", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
				if scenario == "cleanup-failed" {
					return true, nil, fmt.Errorf("cleanup denied")
				}
				options := action.(clienttesting.DeleteAction).GetDeleteOptions()
				if options.Preconditions == nil || options.Preconditions.UID == nil {
					t.Fatal("cleanup lacks namespace identity precondition")
				}
				return false, nil, nil
			})
			classResource := schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}
			class := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshotClass", "metadata": map[string]any{"name": "snapshot"}, "driver": "generic.csi", "deletionPolicy": "Delete"}}
			dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{classResource: "VolumeSnapshotClassList"}, class)
			dynamicClient.PrependReactor("get", "volumesnapshots", func(clienttesting.Action) (bool, runtime.Object, error) {
				if scenario == "snapshot-failed" {
					return true, nil, fmt.Errorf("snapshot failed")
				}
				return true, &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"readyToUse": true}}}, nil
			})
			reader := NewKubernetesClusterReaderWithClients(client, dynamicClient, nil)
			var result StorageValidationResult
			expectedClass, expectedMode := "temporary", corev1.ReadOnlyMany
			if scenario == "source-only" {
				result = reader.ValidateSourceStorageClass(context.Background(), "hypercdr-agent", "source", "source-run", "busybox:1.37.0")
				expectedClass, expectedMode = "source", corev1.ReadWriteOnce
				if !result.SourceOnly || result.ReadOnly {
					t.Fatalf("source mode ignored: %+v", result)
				}
			} else {
				result = reader.ValidateStorageClass(context.Background(), "hypercdr-agent", "source", "run", "busybox:1.37.0")
			}
			expected := "failed"
			if scenario == "passed" || scenario == "source-only" {
				expected = "passed"
			}
			if result.Status != expected || result.CompletedAt.IsZero() || result.TemporaryStorageClass != expectedClass || (scenario != "source-only" && !result.ReadOnly) {
				t.Fatalf("unexpected result: %+v", result)
			}
			cleanupCount := 0
			for _, action := range client.Actions() {
				if scenario == "source-only" && action.GetResource().Resource == "configmaps" {
					t.Fatal("source-only validation read the backup mapping")
				}
				if action.GetVerb() == "delete" && action.GetResource().Resource == "namespaces" {
					cleanupCount++
				}
				if action.GetVerb() == "create" && action.GetResource().Resource == "persistentvolumeclaims" {
					claim := action.(clienttesting.CreateAction).GetObject().(*corev1.PersistentVolumeClaim)
					if claim.Name == "restored" && (*claim.Spec.StorageClassName != expectedClass || claim.Spec.AccessModes[0] != expectedMode || claim.Spec.DataSource == nil) {
						t.Fatalf("mapping ignored: %+v", claim.Spec)
					}
				}
			}
			if scenario == "namespace-collision" {
				if cleanupCount != 0 {
					t.Fatal("deleted foreign namespace")
				}
			} else if cleanupCount != 1 {
				t.Fatalf("cleanup attempts: %d", cleanupCount)
			}
			if scenario == "cleanup-failed" && result.CleanupError == "" {
				t.Fatal("cleanup failure not reported")
			}
		})
	}
}
