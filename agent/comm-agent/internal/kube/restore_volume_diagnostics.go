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
	if !canceled && progress.Phase == "Accepted" {
		a.attachRestorePreparationFailure(ctx, item, progress)
	}
	if !canceled && progress.ErrorCode == "" && progress.Phase != "Canceled" && progress.Phase != "Failed" && progress.Phase != "Canceling" {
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
	if storageClass, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName"); storageClass != "" {
		progress.Diagnostics = append(progress.Diagnostics, "Temporary PVC StorageClass: "+storageClass)
	}
	if requested, _, _ := unstructured.NestedString(pvc.Object, "spec", "resources", "requests", "storage"); requested != "" {
		progress.Diagnostics = append(progress.Diagnostics, "Requested storage: "+requested)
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

func (a *DynamicManifestApplier) attachRestorePreparationFailure(ctx context.Context, item unstructured.Unstructured, progress *VolumeProgressItem) {
	created := item.GetCreationTimestamp()
	if created.IsZero() {
		return
	}
	pvc, pvcErr := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}).Namespace(item.GetNamespace()).Get(ctx, item.GetName(), metav1.GetOptions{})
	if pvcErr == nil {
		pvcPhase, _, _ := unstructured.NestedString(pvc.Object, "status", "phase")
		if pvcPhase == "Pending" && pvc.GetUID() != "" {
			events, eventErr := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(item.GetNamespace()).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + string(pvc.GetUID())})
			if eventErr == nil {
				for _, event := range events.Items {
					uid, _, _ := unstructured.NestedString(event.Object, "involvedObject", "uid")
					reason, _, _ := unstructured.NestedString(event.Object, "reason")
					message, _, _ := unstructured.NestedString(event.Object, "message")
					if timestamp := event.GetCreationTimestamp(); !timestamp.IsZero() && timestamp.Before(&created) {
						continue
					}
					if uid != string(pvc.GetUID()) || reason != "ProvisioningFailed" || !permanentStorageProvisioningFailure(message) {
						continue
					}
					progress.ErrorCode = "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE"
					progress.Message = fmt.Sprintf("Restore preparation cannot provision temporary PVC %s/%s: %s. Check the target StorageClass configuration, permissions and capacity, then retry.", item.GetNamespace(), item.GetName(), message)
					return
				}
			}
		}
	}
	pod, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "pods"}).Namespace(item.GetNamespace()).Get(ctx, item.GetName(), metav1.GetOptions{})
	if err != nil {
		return
	}
	phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase")
	if phase != "Pending" {
		return
	}
	events, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(item.GetNamespace()).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + string(pod.GetUID())})
	if err != nil {
		return
	}
	for _, event := range events.Items {
		if timestamp := event.GetCreationTimestamp(); !timestamp.IsZero() && timestamp.Before(&created) {
			continue
		}
		uid, _, _ := unstructured.NestedString(event.Object, "involvedObject", "uid")
		reason, _, _ := unstructured.NestedString(event.Object, "reason")
		message, _, _ := unstructured.NestedString(event.Object, "message")
		if uid == "" || uid != string(pod.GetUID()) || (reason != "FailedAttachVolume" && reason != "FailedScheduling" && reason != "FailedMount") {
			continue
		}
		lower := strings.ToLower(message)
		if !strings.Contains(lower, "insufficient storage") && !strings.Contains(lower, "un-schedulable replicas") && !strings.Contains(lower, "does not have local volume") && !strings.Contains(lower, "no space left on device") {
			continue
		}
		progress.ErrorCode = "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE"
		progress.Message = fmt.Sprintf("Restore preparation cannot provision or attach storage for Pod %s/%s: %s. Check target storage capacity and replica scheduling, then retry.", item.GetNamespace(), item.GetName(), message)
		progress.Node, _, _ = unstructured.NestedString(pod.Object, "spec", "nodeName")
		return
	}
}

func permanentStorageProvisioningFailure(message string) bool {
	lower := strings.ToLower(message)
	for _, fragment := range []string{"does not exist", "not found", "invalidargument", "invalid parameter", "invalid configuration", "quota exceeded", "exceeded quota", "insufficient storage", "permission denied", "forbidden", "no available nodes", "no space left on device"} {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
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
