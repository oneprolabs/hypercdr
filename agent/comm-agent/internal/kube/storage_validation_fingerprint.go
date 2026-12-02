package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	corev1 "k8s.io/api/core/v1"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (r *KubernetesClusterReader) storageValidationFingerprint(ctx context.Context, namespace, source string) (string, error) {
	return r.storageValidationFingerprintForMode(ctx, namespace, source, false)
}

func (r *KubernetesClusterReader) storageValidationFingerprintForMode(ctx context.Context, namespace, source string, sourceOnly bool) (string, error) {
	class, err := r.clientset.StorageV1().StorageClasses().Get(ctx, source, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	var config *corev1.ConfigMap
	if !sourceOnly {
		config, err = r.clientset.CoreV1().ConfigMaps(namespace).Get(ctx, "node-agent-config", metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return "", err
		}
	}
	var configData map[string]string
	temporary := source
	if config != nil && !sourceOnly {
		configData = config.Data
		var settings struct {
			BackupPVC map[string]struct {
				StorageClass string `json:"storageClass"`
			} `json:"backupPVC"`
		}
		if err := json.Unmarshal([]byte(config.Data["node-agent-config.json"]), &settings); err != nil {
			return "", err
		}
		if settings.BackupPVC[source].StorageClass != "" {
			temporary = settings.BackupPVC[source].StorageClass
		}
	}
	cloneClass, err := r.clientset.StorageV1().StorageClasses().Get(ctx, temporary, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	classes, err := r.dynamic.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	matching := []unstructured.Unstructured{}
	for _, snapshot := range classes.Items {
		driver, _, _ := unstructured.NestedString(snapshot.Object, "driver")
		if driver == class.Provisioner {
			matching = append(matching, snapshot)
		}
	}
	sort.Slice(matching, func(left, right int) bool { return matching[left].GetName() < matching[right].GetName() })
	driver, err := r.clientset.StorageV1().CSIDrivers().Get(ctx, class.Provisioner, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return "", err
	}
	raw, err := json.Marshal([]any{class, cloneClass, matching, configData, driver, sourceOnly})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}
