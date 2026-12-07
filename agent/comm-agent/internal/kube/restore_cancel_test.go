package kube

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestRestoreCancelRequiresTerminalOperationAndTemporaryCleanup(t *testing.T) {
	for _, scenario := range []string{"active", "temporary-pod", "temporary-pvc", "clean", "api-forbidden", "cleanup-read-forbidden"} {
		t.Run(scenario, func(t *testing.T) {
			downloads := schema.GroupVersionResource{Group: "velero.io", Version: "v2alpha1", Resource: "datadownloads"}
			phase := "Canceled"
			if scenario == "active" {
				phase = "Accepted"
			}
			download := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "velero.io/v2alpha1", "kind": "DataDownload",
				"metadata": map[string]any{"name": "download", "namespace": "agent", "uid": "download-uid", "labels": map[string]any{"velero.io/restore-name": "restore"}},
				"status":   map[string]any{"phase": phase},
			}}
			objects := []runtime.Object{download}
			if scenario == "temporary-pod" || scenario == "temporary-pvc" {
				kind := "Pod"
				if scenario == "temporary-pvc" {
					kind = "PersistentVolumeClaim"
				}
				objects = append(objects, &unstructured.Unstructured{Object: map[string]any{
					"apiVersion": "v1", "kind": kind, "metadata": map[string]any{"name": "download", "namespace": "agent", "ownerReferences": []any{map[string]any{"apiVersion": "velero.io/v2alpha1", "kind": "DataDownload", "name": "download", "uid": "download-uid"}}},
				}})
			}
			client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
				downloads: "DataDownloadList",
				{Group: "velero.io", Version: "v1", Resource: "podvolumerestores"}: "PodVolumeRestoreList",
				{Version: "v1", Resource: "events"}:                                "EventList",
			}, objects...)
			if scenario == "api-forbidden" {
				client.PrependReactor("list", "podvolumerestores", func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "velero.io", Resource: "podvolumerestores"}, "", errors.New("denied"))
				})
			}
			if scenario == "cleanup-read-forbidden" {
				client.PrependReactor("get", "persistentvolumeclaims", func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumeclaims"}, "download", errors.New("denied"))
				})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			err := (&DynamicManifestApplier{client: client}).CancelRestoreVolumeOperations(ctx, "agent", "restore")
			if (err == nil) != (scenario == "clean") {
				t.Fatalf("unconfirmed cleanup accepted: %v", err)
			}
			updated, readErr := client.Resource(downloads).Namespace("agent").Get(context.Background(), "download", metav1.GetOptions{})
			if readErr != nil {
				t.Fatal(readErr)
			}
			requested, _, _ := unstructured.NestedBool(updated.Object, "spec", "cancel")
			if !requested {
				t.Fatal("cancel was not requested")
			}
		})
	}
}
