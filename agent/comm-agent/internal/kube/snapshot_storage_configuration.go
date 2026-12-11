package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var snapshotValidationClasses = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}

type SnapshotStorageSelection struct {
	TemporaryParameters *map[string]string `json:"temporaryParameters,omitempty"`
	Namespace           string             `json:"namespace"`
	PVC                 string             `json:"pvc"`
	SnapshotClass       string             `json:"snapshotClass"`
}

func (r *KubernetesClusterReader) boundSnapshotDriver(ctx context.Context, namespace, name, storageClass string) (string, error) {
	claim, err := r.clientset.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if claim.DeletionTimestamp != nil || claim.Status.Phase != corev1.ClaimBound || claim.Spec.VolumeName == "" || claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != storageClass {
		return "", fmt.Errorf("PVC %s/%s is not bound in storage class %s", namespace, name, storageClass)
	}
	volume, err := r.clientset.CoreV1().PersistentVolumes().Get(ctx, claim.Spec.VolumeName, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	owner := volume.Spec.ClaimRef
	if volume.DeletionTimestamp != nil || owner == nil || claim.UID == "" || owner.UID != claim.UID || owner.Namespace != namespace || owner.Name != name || volume.Spec.StorageClassName != storageClass || volume.Spec.CSI == nil || volume.Spec.CSI.Driver == "" {
		return "", fmt.Errorf("PV %s has no matching CSI binding for PVC %s/%s", volume.Name, namespace, name)
	}
	return volume.Spec.CSI.Driver, nil
}

func snapshotStorageFingerprint(class *storagev1.StorageClass, snapshot *unstructured.Unstructured) (string, error) {
	// Resource versions and managed fields can change without changing provisioning.
	deletePolicy, _, _ := unstructured.NestedString(snapshot.Object, "deletionPolicy")
	driver, _, _ := unstructured.NestedString(snapshot.Object, "driver")
	parameters, _, err := unstructured.NestedStringMap(snapshot.Object, "parameters")
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal([]any{
		class.Name, class.UID, class.Provisioner, class.Parameters, class.ReclaimPolicy,
		class.VolumeBindingMode, class.MountOptions, class.AllowedTopologies,
		snapshot.GetName(), snapshot.GetUID(), driver, deletePolicy, parameters,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

const temporarySnapshotSourceLabel = "hypercdr.io/snapshot-temp-source"

func temporaryStorageFingerprint(class *storagev1.StorageClass) string {
	parameters := class.Parameters
	if len(parameters) == 0 {
		parameters = nil
	}
	raw, _ := json.Marshal([]any{class.UID, class.Provisioner, parameters, class.ReclaimPolicy, class.VolumeBindingMode, class.MountOptions, class.AllowedTopologies, class.AllowVolumeExpansion})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (r *KubernetesClusterReader) prepareSnapshotTemporaryStorage(ctx context.Context, source *storagev1.StorageClass, parameters map[string]string) (*storagev1.StorageClass, error) {
	if source.UID == "" {
		return nil, fmt.Errorf("source storage class identity is missing")
	}
	candidate := source.DeepCopy()
	policy := corev1.PersistentVolumeReclaimDelete
	candidate.ReclaimPolicy = &policy
	candidate.Parameters = parameters
	key := temporaryStorageFingerprint(candidate)
	candidate.ObjectMeta = metav1.ObjectMeta{Name: "hcdr-snapshot-temp-" + key[:24], Labels: map[string]string{temporarySnapshotSourceLabel: string(source.UID)}}
	classes := r.clientset.StorageV1().StorageClasses()
	class, err := classes.Create(ctx, candidate, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		class, err = classes.Get(ctx, candidate.Name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, err
	}
	if class.DeletionTimestamp != nil || class.Labels[temporarySnapshotSourceLabel] != string(source.UID) {
		return nil, fmt.Errorf("temporary storage class %s has a different owner", candidate.Name)
	}
	expected := candidate.DeepCopy()
	expected.UID = class.UID
	if temporaryStorageFingerprint(class) != temporaryStorageFingerprint(expected) ||
		!reflect.DeepEqual(class.AllowVolumeExpansion, expected.AllowVolumeExpansion) {
		return nil, fmt.Errorf("temporary storage class %s does not match the requested configuration", candidate.Name)
	}
	return class, nil
}
