package kube

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestOnDemandStoragePreparationRequiresFreshAcknowledgement(t *testing.T) {
	for _, failure := range []string{"", "validate", "sync", "timeout", "lock-timeout"} {
		t.Run(failure, func(t *testing.T) {
			image := "velero:test-on-demand-cache-v1"
			location := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "velero.io/v1", "kind": "BackupStorageLocation", "metadata": map[string]any{"name": "store", "namespace": "agent"}}}
			deployment := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "velero", "namespace": "agent"}, "spec": map[string]any{"template": map[string]any{"metadata": map[string]any{"annotations": map[string]any{"hypercdr.io/storage-on-demand-supported": "v1", "hypercdr.io/storage-on-demand-image": image}}, "spec": map[string]any{"containers": []any{map[string]any{"name": "velero", "image": image}}}}}}}
			cli := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{storageLocationResource: "BackupStorageLocationList", repositoryResource: "BackupRepositoryList"}, location, deployment)
			var operations []string
			cli.PrependReactor("get", "backupstoragelocations", func(action ktesting.Action) (bool, runtime.Object, error) {
				object, err := cli.Tracker().Get(storageLocationResource, "agent", "store")
				if err != nil {
					return true, nil, err
				}
				current := object.DeepCopyObject().(*unstructured.Unstructured)
				annotations := current.GetAnnotations()
				for _, operation := range []string{"validate", "sync"} {
					if annotations["hypercdr.io/"+operation+"-request"] != "" && failure != "timeout" {
						if operation == "sync" && annotations["hypercdr.io/sync-backup"] != "selected-backup" {
							t.Fatal("sync was not scoped to selected backup")
						}
						annotations["hypercdr.io/"+operation+"-completed"] = annotations["hypercdr.io/"+operation+"-request"]
						annotations["hypercdr.io/"+operation+"-result"] = "succeeded"
						if failure == operation {
							annotations["hypercdr.io/"+operation+"-result"] = "failed"
						}
						operations = append(operations, operation)
					}
				}
				current.SetAnnotations(annotations)
				if failure == "validate" {
					if err := unstructured.SetNestedField(current.Object, "dial tcp: lookup bucket.example on 10.0.0.10:53: no such host", "status", "message"); err != nil {
						t.Fatal(err)
					}
				}
				return true, current, nil
			})
			runtimeManager := NewDynamicManifestApplierWithClient(cli)
			if failure == "lock-timeout" {
				lock := make(chan struct{}, 1)
				lock <- struct{}{}
				runtimeManager.storageRequests.Store("agent/store", lock)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			err := runtimeManager.PrepareObjectStorage(ctx, "agent", "store", "selected-backup")
			if failure == "" && err != nil {
				t.Fatal(err)
			}
			if failure != "" && err == nil {
				t.Fatal("failed or unacknowledged preflight was accepted")
			}
			if failure == "lock-timeout" {
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "storage preparation lock") {
					t.Fatalf("expected a lock-specific deadline error, got %v", err)
				}
				return
			}
			if failure == "timeout" && (!errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "Velero storage validation")) {
				t.Fatalf("expected a validation-specific deadline error, got %v", err)
			}
			if failure == "validate" {
				if strings.Contains(strings.Join(operations, ","), "sync") {
					t.Fatal("sync started after validation failed")
				}
				if !strings.Contains(err.Error(), "Object storage DNS lookup failed for bucket.example.") {
					t.Fatalf("validation failure did not retain the endpoint diagnostic: %v", err)
				}
			}
			stored, err := cli.Resource(storageLocationResource).Namespace("agent").Get(t.Context(), "store", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			period, _, _ := unstructured.NestedString(stored.Object, "spec", "backupSyncPeriod")
			if period != "0s" {
				t.Fatal("periodic sync remained enabled")
			}
		})
	}
}

func TestOnDemandStorageRejectsDowngradedManagedLocation(t *testing.T) {
	location := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "velero.io/v1", "kind": "BackupStorageLocation", "metadata": map[string]any{"name": "store", "namespace": "agent", "annotations": map[string]any{storageAccessPolicy: "on-demand-v1"}}}}
	cli := fake.NewSimpleDynamicClient(runtime.NewScheme(), location)
	applier := NewDynamicManifestApplierWithClient(cli)
	err := applier.PrepareObjectStorage(t.Context(), "agent", "store", "")
	if err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("managed storage silently accepted unsupported Velero: %v", err)
	}
	for _, action := range cli.Actions() {
		if action.GetVerb() == "patch" {
			t.Fatal("unsupported installation was modified")
		}
	}
	location.SetAnnotations(nil)
	if err := cli.Tracker().Update(storageLocationResource, location, "agent"); err != nil {
		t.Fatal(err)
	}
	if err := applier.PrepareObjectStorage(t.Context(), "agent", "store", ""); err != nil {
		t.Fatalf("legacy unmanaged storage compatibility failed: %v", err)
	}
}

func TestStorageValidationDiagnostic(t *testing.T) {
	for _, tc := range []struct{ message, want string }{
		{`Get "https://bucket.example/?X-Amz-Signature=secret": dial tcp: lookup bucket.example on 10.0.0.10:53: no such host`, "Object storage DNS lookup failed for bucket.example."},
		{"dial tcp: lookup bucket.example: no such host", "Object storage DNS lookup failed for bucket.example."},
		{"operation error S3: ListObjectsV2, StatusCode: 403, api error AccessDenied", "Object storage denied access (AccessDenied or HTTP 403)."},
		{"Get endpoint: x509: certificate signed by unknown authority", "Object storage TLS verification or handshake failed."},
		{`unknown provider error with https://example/?X-Amz-Signature=secret`, ""},
	} {
		if got := storageValidationDiagnostic(tc.message); got != tc.want {
			t.Errorf("storageValidationDiagnostic() = %q, want %q", got, tc.want)
		}
	}
}
