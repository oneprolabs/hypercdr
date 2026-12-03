package kube

import (
	"context"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (a *DynamicManifestApplier) attachRestoreVolumeDiagnostics(ctx context.Context, item unstructured.Unstructured, progress *VolumeProgressItem) {
	progress.Node, _, _ = unstructured.NestedString(item.Object, "status", "node")
	canceled, _, _ := unstructured.NestedBool(item.Object, "spec", "cancel")
	if !canceled && progress.Phase != "Canceled" && progress.Phase != "Failed" && progress.Phase != "Canceling" {
		return
	}
	pod, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "pods"}).Namespace(item.GetNamespace()).Get(ctx, item.GetName(), metav1.GetOptions{})
	if err == nil {
		if node, _, _ := unstructured.NestedString(pod.Object, "spec", "nodeName"); node != "" {
			progress.Node = node
		}
		for _, field := range []string{"phase", "reason", "message"} {
			if value, _, _ := unstructured.NestedString(pod.Object, "status", field); value != "" {
				progress.Diagnostics = append(progress.Diagnostics, "Pod "+field+": "+value)
			}
		}
		for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
			statuses, _, _ := unstructured.NestedSlice(pod.Object, "status", field)
			for _, raw := range statuses {
				status, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				terminated, found, _ := unstructured.NestedMap(status, "state", "terminated")
				if found {
					progress.Diagnostics = append(progress.Diagnostics, fmt.Sprintf("Container %v: reason=%v exitCode=%v message=%v", status["name"], terminated["reason"], terminated["exitCode"], terminated["message"]))
				}
			}
		}
	}
	progress.Diagnostics = append(progress.Diagnostics, a.restoreWarningEvents(ctx, item.GetNamespace(), item.GetName(), item.GetCreationTimestamp())...)
	pvc, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}).Namespace(item.GetNamespace()).Get(ctx, item.GetName(), metav1.GetOptions{})
	if err != nil {
		return
	}
	pvName, _, _ := unstructured.NestedString(pvc.Object, "spec", "volumeName")
	if pvName == "" {
		return
	}
	progress.Diagnostics = append(progress.Diagnostics, "Temporary PV: "+pvName)
	pv, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumes"}).Get(ctx, pvName, metav1.GetOptions{})
	if err != nil {
		return
	}
	driver, _, _ := unstructured.NestedString(pv.Object, "spec", "csi", "driver")
	if driver != "" {
		progress.Diagnostics = append(progress.Diagnostics, "CSI driver: "+driver)
	}
	if driver == "driver.longhorn.io" {
		volume, _, _ := unstructured.NestedString(pv.Object, "spec", "csi", "volumeHandle")
		if volume != "" {
			progress.Diagnostics = append(progress.Diagnostics, a.restoreWarningEvents(ctx, "longhorn-system", volume, item.GetCreationTimestamp())...)
		}
	}
}

func (a *DynamicManifestApplier) restoreWarningEvents(ctx context.Context, namespace, name string, since metav1.Time) []string {
	events, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(namespace).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.name=" + name})
	if err != nil {
		return nil
	}
	var details []string
	for _, event := range events.Items {
		objectName, _, _ := unstructured.NestedString(event.Object, "involvedObject", "name")
		eventType, _, _ := unstructured.NestedString(event.Object, "type")
		createdAt := event.GetCreationTimestamp()
		if objectName != name || eventType != "Warning" || (!since.IsZero() && !createdAt.IsZero() && createdAt.Time.Before(since.Time)) {
			continue
		}
		reason, _, _ := unstructured.NestedString(event.Object, "reason")
		message, _, _ := unstructured.NestedString(event.Object, "message")
		if len(message) > 1500 {
			message = message[:1500]
		}
		details = append(details, fmt.Sprintf("%s/%s %s: %s", namespace, name, reason, strings.TrimSpace(message)))
		if len(details) == 6 {
			break
		}
	}
	return details
}
