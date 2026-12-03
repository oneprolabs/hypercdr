package kube

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestRecoveryNamespaceCleanupOwnership(t *testing.T) {
	for _, scenario := range []string{"owned", "missing", "foreign-task", "takeover", "replacement", "preexisting", "legacy", "system"} {
		t.Run(scenario, func(t *testing.T) {
			object := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "target", "uid": "original", "labels": map[string]any{recoveryTaskLabel: "task", recoveryTypeLabel: "drill"}}}}
			proof := RecoveryNamespaceOwnership{Namespace: "target", UID: "original", TaskID: "task", Type: "drill", Created: true}
			switch scenario {
			case "foreign-task":
				proof.TaskID = "other"
			case "takeover":
				object.SetLabels(map[string]string{recoveryTaskLabel: "task", recoveryTypeLabel: "takeover"})
			case "replacement":
				object.SetUID("replacement")
			case "preexisting":
				proof.Created = false
			case "legacy":
				object.SetLabels(nil)
			case "system":
				proof.Namespace = "default"
				object.SetName("default")
			}
			var objects []runtime.Object
			if scenario != "missing" {
				objects = append(objects, object)
			}
			client := fake.NewSimpleDynamicClient(runtime.NewScheme(), objects...)
			applier := NewDynamicManifestApplierWithClient(ownershipCheckingClient{Interface: client, check: func(options metav1.DeleteOptions) {
				if options.Preconditions == nil || options.Preconditions.UID == nil || string(*options.Preconditions.UID) != "original" {
					t.Fatal("deletion must bind original UID")
				}
			}})
			err := applier.DeleteOwnedRecoveryNamespace(context.Background(), proof, "drill")
			allowed := scenario == "owned" || scenario == "missing"
			if (err == nil) != allowed {
				t.Fatalf("allowed=%v err=%v", allowed, err)
			}
			for _, action := range client.Actions() {
				if _, ok := action.(clienttesting.DeleteAction); ok {
					if !allowed {
						t.Fatal("unsafe namespace deletion attempted")
					}
				}
			}
		})
	}
}

func TestRecoveryCleanupRejectsReplacementBetweenVerificationAndDelete(t *testing.T) {
	object := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "target", "uid": "original", "labels": map[string]any{recoveryTaskLabel: "task", recoveryTypeLabel: "takeover"}}}}
	client := fake.NewSimpleDynamicClient(runtime.NewScheme(), object)
	client.PrependReactor("delete", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "namespaces"}, "target", nil)
	})
	applier := NewDynamicManifestApplierWithClient(ownershipCheckingClient{Interface: client, check: func(options metav1.DeleteOptions) {
		if options.Preconditions == nil || options.Preconditions.UID == nil || *options.Preconditions.UID != "original" {
			t.Fatal("replacement race was not guarded by a UID precondition")
		}
	}})
	err := applier.DeleteOwnedRecoveryNamespace(context.Background(), RecoveryNamespaceOwnership{Namespace: "target", UID: "original", TaskID: "task", Type: "takeover", Created: true}, "takeover")
	if !apierrors.IsConflict(err) {
		t.Fatalf("replacement conflict must be preserved: %v", err)
	}
}

func TestPrepareRecoveryNamespaceCreatesOwnedNamespace(t *testing.T) {
	client := fake.NewSimpleDynamicClient(runtime.NewScheme())
	client.PrependReactor("create", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		object := action.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured)
		object.SetUID("created-uid")
		return false, nil, nil
	})
	applier := NewDynamicManifestApplierWithClient(client)
	for attempt := 0; attempt < 2; attempt++ {
		proof, err := applier.PrepareRecoveryNamespace(context.Background(), "target", "task", "takeover")
		if err != nil || !proof.Created || proof.UID != "created-uid" {
			t.Fatalf("missing durable creation identity: %+v %v", proof, err)
		}
	}
	proof, err := applier.PrepareRecoveryNamespace(context.Background(), "target", "other-task", "drill")
	if err != nil || proof.Created {
		t.Fatalf("another task claimed namespace: %+v %v", proof, err)
	}
}

type ownershipCheckingClient struct {
	dynamic.Interface
	check func(metav1.DeleteOptions)
}

func (client ownershipCheckingClient) Resource(resource schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	return ownershipCheckingResource{NamespaceableResourceInterface: client.Interface.Resource(resource), check: client.check}
}

type ownershipCheckingResource struct {
	dynamic.NamespaceableResourceInterface
	check func(metav1.DeleteOptions)
}

func (resource ownershipCheckingResource) Delete(ctx context.Context, name string, options metav1.DeleteOptions, subresources ...string) error {
	resource.check(options)
	return resource.NamespaceableResourceInterface.Delete(ctx, name, options, subresources...)
}

func TestPrepareRecoveryNamespaceNeverClaimsExistingNamespace(t *testing.T) {
	object := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "business", "uid": "existing"}}}
	client := fake.NewSimpleDynamicClient(runtime.NewScheme(), object)
	applier := NewDynamicManifestApplierWithClient(client)
	proof, err := applier.PrepareRecoveryNamespace(context.Background(), "business", "task", "takeover")
	if err != nil || proof.Created || proof.UID != "existing" {
		t.Fatalf("existing namespace claimed: %+v %v", proof, err)
	}
	current, err := client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}).Get(context.Background(), "business", metav1.GetOptions{})
	if err != nil || len(current.GetLabels()) != 0 {
		t.Fatalf("existing namespace modified: %v %v", current, err)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() != "get" {
			t.Fatalf("existing namespace mutated: %v", action)
		}
	}
}
