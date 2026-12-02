package kube

import (
	"context"
	"fmt"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type StorageValidationClass struct {
	Name              string   `json:"name"`
	Driver            string   `json:"driver"`
	Usage             string   `json:"usage"`
	Namespaces        []string `json:"namespaces"`
	BusinessPVCs      int      `json:"businessPVCs"`
	SystemPVCs        int      `json:"systemPVCs"`
	Verification      string   `json:"verification"`
	Prerequisites     string   `json:"prerequisites"`
	Reason            string   `json:"reason,omitempty"`
	Fingerprint       string   `json:"fingerprint,omitempty"`
	SourceFingerprint string   `json:"sourceFingerprint,omitempty"`
}

func (r *KubernetesClusterReader) ReadStorageValidationClasses(ctx context.Context, agentNamespace string) ([]StorageValidationClass, error) {
	classes, err := r.clientset.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list storage classes: %w", err)
	}
	claims, err := r.clientset.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list storage class PVC usage: %w", err)
	}
	snapshotCounts := map[string]int{}
	snapshotError := "Snapshot API client is unavailable"
	if r.dynamic != nil {
		snapshots, err := r.dynamic.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}).List(ctx, metav1.ListOptions{})
		if err != nil {
			snapshotError = err.Error()
		} else {
			snapshotError = ""
			for _, snapshot := range snapshots.Items {
				driver, _, _ := unstructured.NestedString(snapshot.Object, "driver")
				if snapshot.GetDeletionTimestamp() == nil {
					snapshotCounts[driver]++
				}
			}
		}
	}
	items := make([]StorageValidationClass, 0, len(classes.Items))
	for _, class := range classes.Items {
		item := StorageValidationClass{Name: class.Name, Driver: class.Provisioner, Usage: "unused", Verification: "unverified", Namespaces: []string{}}
		item.Prerequisites = "unmet"
		switch {
		case snapshotError != "":
			item.Reason = snapshotError
		case snapshotCounts[class.Provisioner] == 0:
			item.Reason = "No matching VolumeSnapshotClass"
		case snapshotCounts[class.Provisioner] > 1:
			item.Reason = "Multiple matching snapshot classes; explicit selection required"
		default:
			item.Prerequisites = "configured"
			item.Reason = "Read-only checks only; actual snapshot and restore are unverified"
		}
		if item.Prerequisites == "configured" {
			item.Fingerprint, _ = r.storageValidationFingerprint(ctx, agentNamespace, class.Name)
			item.SourceFingerprint, _ = r.storageValidationFingerprintForMode(ctx, agentNamespace, class.Name, true)
		}
		namespaces := map[string]bool{}
		for _, claim := range claims.Items {
			if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != class.Name || claim.DeletionTimestamp != nil {
				continue
			}
			if claim.Labels["hypercdr.io/storage-validation"] != "" {
				continue
			}
			namespaces[claim.Namespace] = true
			if claim.Namespace == agentNamespace || claim.Namespace == "kube-system" || claim.Namespace == "kube-public" || claim.Namespace == "kube-node-lease" || strings.HasPrefix(claim.Namespace, "hcdr-storage-validation-") {
				item.SystemPVCs++
			} else {
				item.BusinessPVCs++
			}
		}
		if item.BusinessPVCs > 0 {
			item.Usage = "business"
		} else if item.SystemPVCs > 0 {
			item.Usage = "system"
		}
		for namespace := range namespaces {
			item.Namespaces = append(item.Namespaces, namespace)
		}
		sort.Strings(item.Namespaces)
		items = append(items, item)
	}
	sort.Slice(items, func(left, right int) bool { return items[left].Name < items[right].Name })
	return items, nil
}
