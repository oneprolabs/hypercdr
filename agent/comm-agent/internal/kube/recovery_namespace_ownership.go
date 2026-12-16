package kube

import (
	"context"
	"fmt"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

const recoveryTaskLabel = "hypercdr.io/recovery-task-id"
const recoveryTypeLabel = "hypercdr.io/recovery-type"

func protectedRecoveryNamespace(namespace string) bool {
	return slices.Contains([]string{"default", "kube-system", "kube-public", "kube-node-lease", "hypercdr-agent", "openshift-adp"}, namespace)
}

type RecoveryNamespaceOwnership = protocol.RecoveryNamespaceOwnership

func (a *DynamicManifestApplier) ReplaceRecoveryNamespaceAndWait(ctx context.Context, namespace, taskID, recoveryType string) error {
	if taskID == "" || (recoveryType != "drill" && recoveryType != "takeover" && recoveryType != "restore") {
		return fmt.Errorf("valid recovery identity is required")
	}
	current, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}).Get(ctx, namespace, metav1.GetOptions{})
	if err == nil && current.GetLabels()[recoveryTaskLabel] == taskID && current.GetLabels()[recoveryTypeLabel] == recoveryType {
		if current.GetDeletionTimestamp() != nil {
			return fmt.Errorf("owned namespace %q is terminating", namespace)
		}
		return nil
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return a.replaceNamespaceAndWait(ctx, namespace, map[string]string{recoveryTaskLabel: taskID, recoveryTypeLabel: recoveryType})
}

func (a *DynamicManifestApplier) PrepareRecoveryNamespace(ctx context.Context, namespace, taskID, recoveryType string) (RecoveryNamespaceOwnership, error) {
	proof := RecoveryNamespaceOwnership{Namespace: namespace, TaskID: taskID, Type: recoveryType}
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(taskID) == "" || (recoveryType != "drill" && recoveryType != "takeover" && recoveryType != "restore") {
		return proof, fmt.Errorf("namespace, task identity, and valid recovery type are required")
	}
	resource := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"})
	current, err := resource.Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		current, err = resource.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{
				"name": namespace, "labels": map[string]any{recoveryTaskLabel: taskID, recoveryTypeLabel: recoveryType},
			},
		}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			current, err = resource.Get(ctx, namespace, metav1.GetOptions{})
		}
	}
	if err != nil {
		return proof, err
	}
	if current.GetDeletionTimestamp() != nil {
		return proof, fmt.Errorf("target namespace %q is terminating", namespace)
	}
	proof.UID = string(current.GetUID())
	proof.Created = current.GetLabels()[recoveryTaskLabel] == taskID && current.GetLabels()[recoveryTypeLabel] == recoveryType && proof.UID != ""
	return proof, nil
}

func (a *DynamicManifestApplier) VerifyRecoveryNamespaceOwnership(ctx context.Context, proof RecoveryNamespaceOwnership, expectedType string) error {
	if !proof.Created || proof.Namespace == "" || protectedRecoveryNamespace(proof.Namespace) || proof.UID == "" || proof.TaskID == "" || proof.Type != expectedType || (expectedType != "drill" && expectedType != "takeover") {
		return fmt.Errorf("namespace creation ownership is not established")
	}
	resource := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"})
	current, err := resource.Get(ctx, proof.Namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if string(current.GetUID()) != proof.UID || current.GetLabels()[recoveryTaskLabel] != proof.TaskID || current.GetLabels()[recoveryTypeLabel] != expectedType {
		return fmt.Errorf("namespace %q has been replaced or belongs to another recovery", proof.Namespace)
	}
	return nil
}

func (a *DynamicManifestApplier) DeleteOwnedRecoveryNamespace(ctx context.Context, proof RecoveryNamespaceOwnership, expectedType string) error {
	if err := a.VerifyRecoveryNamespaceOwnership(ctx, proof, expectedType); err != nil {
		return err
	}
	resource := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"})
	uid := types.UID(proof.UID)
	if err := resource.Delete(ctx, proof.Namespace, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return a.waitRecoveryNamespaceGone(ctx, proof.Namespace, proof.UID)
}

func (a *DynamicManifestApplier) waitRecoveryNamespaceGone(ctx context.Context, namespace, uid string) error {
	resource := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"})
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	const namespaceDeletionInactivity = 10 * time.Minute
	timer := time.NewTimer(namespaceDeletionInactivity)
	defer timer.Stop()
	lastFinalizerCount := -1
	lastRemainingObjects := -1
	for {
		readCtx, cancelRead := context.WithTimeout(ctx, 20*time.Second)
		current, err := resource.Get(readCtx, namespace, metav1.GetOptions{})
		cancelRead()
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if uid == "" || string(current.GetUID()) != uid {
			return fmt.Errorf("namespace %q was recreated during cleanup; replacement was not deleted", namespace)
		}
		remaining := len(current.GetFinalizers())
		// The namespace controller publishes remaining resources and
		// finalizers as status conditions. Reset only when those counts
		// actually decrease; repeated watches alone are not progress.
		if value, found, _ := unstructured.NestedStringSlice(current.Object, "spec", "finalizers"); found {
			remaining += len(value)
		}
		progressed := lastFinalizerCount < 0 || remaining < lastFinalizerCount
		if progressed {
			lastFinalizerCount = remaining
		}
		if objects, known := namespaceRemainingObjects(current); known && (lastRemainingObjects < 0 || objects < lastRemainingObjects) {
			lastRemainingObjects = objects
			progressed = true
		}
		if progressed {
			timer.Reset(namespaceDeletionInactivity)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("no observable resource or finalizer progress deleting owned namespace %q", namespace)
		case <-ticker.C:
		}
	}
}

var namespaceDeletionCount = regexp.MustCompile(`has ([0-9]+) resource instances?`)

func namespaceRemainingObjects(namespace *unstructured.Unstructured) (int, bool) {
	conditions, _, _ := unstructured.NestedSlice(namespace.Object, "status", "conditions")
	for _, condition := range conditions {
		entry, ok := condition.(map[string]any)
		if !ok || entry["type"] != "NamespaceContentRemaining" {
			continue
		}
		if entry["status"] == "False" {
			return 0, true
		}
		message, _ := entry["message"].(string)
		matches := namespaceDeletionCount.FindAllStringSubmatch(message, -1)
		total := 0
		for _, match := range matches {
			count, err := strconv.Atoi(match[1])
			if err != nil || count > int(^uint(0)>>1)-total {
				return 0, false
			}
			total += count
		}
		return total, len(matches) > 0
	}
	return 0, false
}
