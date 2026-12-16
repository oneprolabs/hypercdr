package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (a *DynamicManifestApplier) attachBackupVolumeDiagnostics(ctx context.Context, item unstructured.Unstructured, progress *VolumeProgressItem) {
	created := item.GetCreationTimestamp()
	if created.IsZero() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	progress.Node, _, _ = unstructured.NestedString(item.Object, "status", "acceptedByNode")
	progress.Diagnostics = a.restoreWarningEvents(ctx, item.GetNamespace(), item.GetName(), created)

	// Provisioning events preserve the PV identity after Velero removes the PVC.
	events, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(item.GetNamespace()).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.name=" + item.GetName()})
	if err != nil {
		return
	}
	for _, event := range events.Items {
		name, _, _ := unstructured.NestedString(event.Object, "involvedObject", "name")
		kind, _, _ := unstructured.NestedString(event.Object, "involvedObject", "kind")
		reason, _, _ := unstructured.NestedString(event.Object, "reason")
		controller, _, _ := unstructured.NestedString(event.Object, "source", "component")
		message, _, _ := unstructured.NestedString(event.Object, "message")
		if name != item.GetName() || kind != "PersistentVolumeClaim" || reason != "ProvisioningSucceeded" || event.GetCreationTimestamp().Time.Before(created.Time) || !strings.Contains(controller, "driver.longhorn.io") {
			continue
		}
		volume, _ := strings.CutPrefix(message, "Successfully provisioned volume ")
		if !strings.HasPrefix(volume, "pvc-") || strings.ContainsAny(volume, " \r\n\t") {
			continue
		}
		if evidence := a.longhornBackupCapacityEvidence(ctx, volume, progress.Node, created); evidence != "" {
			progress.Diagnostics = append([]string{evidence}, progress.Diagnostics...)
		}
		return
	}
}

func (a *DynamicManifestApplier) longhornBackupCapacityEvidence(ctx context.Context, volume, node string, since metav1.Time) string {
	if a.coreClient == nil || node == "" {
		return ""
	}
	pods := a.coreClient.Pods("longhorn-system")
	managers, err := pods.List(ctx, metav1.ListOptions{LabelSelector: "app=longhorn-manager", FieldSelector: "spec.nodeName=" + node})
	if err != nil {
		return ""
	}
	for _, manager := range managers.Items {
		limit := int64(512 * 1024)
		raw, err := pods.GetLogs(manager.Name, &corev1.PodLogOptions{Container: "longhorn-manager", SinceTime: &since, LimitBytes: &limit}).DoRaw(ctx)
		if err == nil && longhornReplicaCapacityFailure(string(raw), volume) {
			return fmt.Sprintf("Longhorn reported insufficient storage for a replica of temporary volume %s on node %s.", volume, node)
		}
	}
	return ""
}

func longhornReplicaCapacityFailure(logs, volume string) bool {
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "insufficient storage:") && strings.Contains(line, "available for replica "+volume+" with size ") {
			return true
		}
	}
	return false
}
