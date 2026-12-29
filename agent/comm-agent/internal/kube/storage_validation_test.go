package kube

import (
	"context"
	"errors"
	"fmt"
	"k8s.io/apimachinery/pkg/types"
	"strings"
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

func TestStorageValidationNamespaceDeletionErrorReportsActiveConditions(t *testing.T) {
	namespace := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "hcdr-storage-validation-test"},
		Status: corev1.NamespaceStatus{Conditions: []corev1.NamespaceCondition{
			{Type: corev1.NamespaceDeletionDiscoveryFailure, Status: corev1.ConditionTrue, Message: "unable to discover an aggregated API"},
			{Type: corev1.NamespaceContentRemaining, Status: corev1.ConditionFalse, Message: "No content remaining"},
		}},
	}
	err := storageValidationNamespaceDeletionError(namespace, context.DeadlineExceeded)
	if !errors.Is(err, context.DeadlineExceeded) ||
		!strings.Contains(err.Error(), namespace.Name) ||
		!strings.Contains(err.Error(), "NamespaceDeletionDiscoveryFailure: unable to discover an aggregated API") ||
		strings.Contains(err.Error(), "NamespaceContentRemaining") {
		t.Fatalf("unexpected deletion error: %v", err)
	}
}

func TestStorageValidationLifecycleAndOwnedCleanup(t *testing.T) {
	for _, scenario := range []string{"passed", "source-only", "explicit-everest", "explicit-everest-existing", "explicit-retain-with-backup", "explicit-retain-without-backup", "explicit-restored-driver-mismatch", "explicit-test-driver-mismatch", "verify-failed", "snapshot-failed", "cleanup-failed", "namespace-collision"} {
		t.Run(scenario, func(t *testing.T) {
			explicit := strings.HasPrefix(scenario, "explicit-")
			retain := strings.HasPrefix(scenario, "explicit-retain-")
			useExisting := scenario == "explicit-everest-existing" || scenario == "explicit-retain-with-backup" || scenario == "explicit-restored-driver-mismatch"
			provisioner := "generic.csi"
			if explicit {
				provisioner = "everest-csi-provisioner"
			}
			sourceClass := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "source"}, Provisioner: provisioner}
			testSourceClass := "source"
			if retain {
				policy := corev1.PersistentVolumeReclaimRetain
				sourceClass.ReclaimPolicy = &policy
				testSourceClass = "temporary"
			}
			client := fake.NewSimpleClientset(
				sourceClass,
				&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "temporary", UID: "temporary-uid"}, Provisioner: provisioner},
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "node-agent-config", Namespace: "hypercdr-agent"}, Data: map[string]string{"node-agent-config.json": `{"backupPVC":{"source":{"storageClass":"temporary","readOnly":true}}}`}},
			)
			var testNamespace string
			if explicit {
				client.PrependReactor("get", "persistentvolumeclaims", func(action clienttesting.Action) (bool, runtime.Object, error) {
					get := action.(clienttesting.GetAction)
					source := "source"
					if get.GetName() == "source" {
						source = testSourceClass
					}
					if get.GetName() == "restored" && useExisting {
						source = "temporary"
					}
					return true, &corev1.PersistentVolumeClaim{
						ObjectMeta: metav1.ObjectMeta{Name: get.GetName(), Namespace: get.GetNamespace(), UID: types.UID(get.GetName())},
						Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &source, VolumeName: get.GetName() + "-pv"},
						Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
					}, nil
				})
				client.PrependReactor("get", "persistentvolumes", func(action clienttesting.Action) (bool, runtime.Object, error) {
					name := action.(clienttesting.GetAction).GetName()
					claim, namespace, driver := "data", "app", "disk.csi.everest.io"
					storage := "source"
					if name == "restored-pv" {
						claim, namespace, storage = "restored", testNamespace, "temporary"
						if scenario == "explicit-restored-driver-mismatch" {
							driver = "unexpected.csi"
						}
					}
					if name == "source-pv" {
						claim = "source"
						namespace = testNamespace
						storage = testSourceClass
						if scenario == "explicit-test-driver-mismatch" {
							driver = "unexpected.csi"
						}
					}
					return true, &corev1.PersistentVolume{
						ObjectMeta: metav1.ObjectMeta{Name: name},
						Spec: corev1.PersistentVolumeSpec{StorageClassName: storage,
							ClaimRef:               &corev1.ObjectReference{Name: claim, Namespace: namespace, UID: types.UID(claim)},
							PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: driver}},
						},
					}, nil
				})
			}
			client.PrependReactor("create", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
				if scenario == "namespace-collision" {
					return true, nil, fmt.Errorf("already exists")
				}
				namespace := action.(clienttesting.CreateAction).GetObject().(*corev1.Namespace)
				namespace.UID = "owned-namespace"
				testNamespace = namespace.Name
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
			objects := []runtime.Object{class}
			if explicit {
				class.Object["driver"] = "disk.csi.everest.io"
				alternate := class.DeepCopy()
				alternate.SetName("another-snapshot")
				objects = append(objects, alternate)
			}
			dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{classResource: "VolumeSnapshotClassList"}, objects...)
			dynamicClient.PrependReactor("get", "volumesnapshots", func(clienttesting.Action) (bool, runtime.Object, error) {
				if scenario == "snapshot-failed" {
					return true, nil, fmt.Errorf("snapshot failed")
				}
				return true, &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"readyToUse": true}}}, nil
			})
			reader := NewKubernetesClusterReaderWithClients(client, dynamicClient, nil)
			var result StorageValidationResult
			expectedClass, expectedMode := "temporary", corev1.ReadOnlyMany
			if explicit {
				selection := SnapshotStorageSelection{Namespace: "app", PVC: "data", SnapshotClass: "snapshot"}
				expectedClass, expectedMode = "source", corev1.ReadWriteOnce
				if useExisting {
					selection.ExistingTemporaryClass = "temporary"
					expectedClass = "temporary"
				}
				result = reader.ValidateSnapshotStorage(context.Background(), "hypercdr-agent", "source", "everest", "busybox:1.37.0", selection, nil)
				if scenario == "explicit-retain-without-backup" {
					if result.Status != "failed" || !strings.Contains(result.Error, "select a backup StorageClass") {
						t.Fatalf("expected an actionable prerequisite failure: %+v", result)
					}
					for _, action := range client.Actions() {
						if action.GetVerb() == "create" {
							t.Fatalf("created resources before selecting a backup class: %v", action)
						}
					}
					return
				}
				if result.Driver != "disk.csi.everest.io" || result.SnapshotClass != "snapshot" || result.Fingerprint == "" {
					t.Fatalf("explicit selection ignored: %+v", result)
				}
			} else if scenario == "source-only" {
				result = reader.ValidateSourceStorageClass(context.Background(), "hypercdr-agent", "source", "source-run", "busybox:1.37.0")
				expectedClass, expectedMode = "source", corev1.ReadWriteOnce
				if !result.SourceOnly || result.ReadOnly {
					t.Fatalf("source mode ignored: %+v", result)
				}
			} else {
				result = reader.ValidateStorageClass(context.Background(), "hypercdr-agent", "source", "run", "busybox:1.37.0")
			}
			expected := "failed"
			if scenario == "passed" || scenario == "source-only" || scenario == "explicit-everest" || scenario == "explicit-everest-existing" || scenario == "explicit-retain-with-backup" {
				expected = "passed"
			}
			if result.Status != expected || result.CompletedAt.IsZero() || result.TemporaryStorageClass != expectedClass || (scenario != "source-only" && !explicit && !result.ReadOnly) {
				t.Fatalf("unexpected result: %+v", result)
			}
			cleanupCount := 0
			for _, action := range client.Actions() {
				if (scenario == "source-only" || explicit) && action.GetResource().Resource == "configmaps" {
					t.Fatal("source-only validation read the backup mapping")
				}
				if action.GetVerb() == "delete" && action.GetResource().Resource == "namespaces" {
					cleanupCount++
				}
				if action.GetVerb() == "create" && action.GetResource().Resource == "persistentvolumeclaims" {
					claim := action.(clienttesting.CreateAction).GetObject().(*corev1.PersistentVolumeClaim)
					if claim.Name == "source" && *claim.Spec.StorageClassName != testSourceClass {
						t.Fatalf("test source PVC used the wrong StorageClass: %s", *claim.Spec.StorageClassName)
					}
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
