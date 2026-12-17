package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var snapshotValidationClasses = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}

type SnapshotStorageSelection struct {
	DeleteStorageClass     string             `json:"deleteStorageClass,omitempty"`
	TemplateStorageClass   string             `json:"templateStorageClass,omitempty"`
	NewTemporaryClass      string             `json:"newTemporaryClass,omitempty"`
	ExistingTemporaryClass string             `json:"existingTemporaryClass,omitempty"`
	TemporaryParameters    *map[string]string `json:"temporaryParameters,omitempty"`
	Namespace              string             `json:"namespace"`
	PVC                    string             `json:"pvc"`
	SnapshotClass          string             `json:"snapshotClass"`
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

func (r *KubernetesClusterReader) prepareSnapshotTemporaryStorage(ctx context.Context, source *storagev1.StorageClass, parameters map[string]string, name string) (*storagev1.StorageClass, error) {
	return r.prepareSnapshotTemporaryStorageFrom(ctx, source, source, parameters, name)
}

func (r *KubernetesClusterReader) prepareSnapshotTemporaryStorageFrom(ctx context.Context, source, template *storagev1.StorageClass, parameters map[string]string, name string) (*storagev1.StorageClass, error) {
	if source.UID == "" {
		return nil, fmt.Errorf("source storage class identity is missing")
	}
	candidate := template.DeepCopy()
	policy := corev1.PersistentVolumeReclaimDelete
	candidate.ReclaimPolicy = &policy
	candidate.Parameters = parameters
	if name == "" {
		key := temporaryStorageFingerprint(candidate)
		name = "hcdr-snapshot-temp-" + key[:24]
	}
	candidate.ObjectMeta = metav1.ObjectMeta{Name: name, Labels: map[string]string{temporarySnapshotSourceLabel: string(source.UID)}}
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

func eligibleExistingSnapshotClass(class, source *storagev1.StorageClass, driver string) bool {
	// Aggregating provisioners can use a different name from the bound PV's CSI driver.
	// The storage probe verifies the actual driver after provisioning the temporary PVC.
	matchesProvisioner := class.Provisioner != "" && (class.Provisioner == source.Provisioner || class.Provisioner == driver)
	return class.Name != source.Name && class.UID != "" && class.DeletionTimestamp == nil && matchesProvisioner &&
		(class.ReclaimPolicy == nil || *class.ReclaimPolicy == corev1.PersistentVolumeReclaimDelete)
}

func (r *KubernetesClusterReader) CreateSnapshotBackupStorage(ctx context.Context, source string, selection SnapshotStorageSelection) (StorageValidationResult, error) {
	result := StorageValidationResult{StorageClass: source, SourceOnly: true, StartedAt: time.Now().UTC()}
	if selection.NewTemporaryClass == "" || selection.NewTemporaryClass == source || selection.TemporaryParameters == nil || selection.ExistingTemporaryClass != "" {
		return result, fmt.Errorf("provide a distinct backup StorageClass name and parameters")
	}
	driver, err := r.boundSnapshotDriver(ctx, selection.Namespace, selection.PVC, source)
	if err != nil {
		return result, err
	}
	class, err := r.clientset.StorageV1().StorageClasses().Get(ctx, source, metav1.GetOptions{})
	if err != nil {
		return result, err
	}
	if class.DeletionTimestamp != nil {
		return result, fmt.Errorf("source StorageClass %s is being deleted", source)
	}
	template := class
	if name := selection.TemplateStorageClass; name != "" && name != source {
		template, err = r.clientset.StorageV1().StorageClasses().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return result, err
		}
		if !eligibleExistingSnapshotClass(template, class, driver) {
			return result, fmt.Errorf("StorageClass %s must match the source provisioner %s or CSI driver %s and use Delete reclaim policy", name, class.Provisioner, driver)
		}
	}
	created, err := r.prepareSnapshotTemporaryStorageFrom(ctx, class, template, *selection.TemporaryParameters, selection.NewTemporaryClass)
	if err != nil {
		return result, err
	}
	result.Driver = driver
	result.TemporaryStorageClass = created.Name
	result.TemporaryFingerprint = temporaryStorageFingerprint(created)
	result.Status = "created"
	result.CompletedAt = time.Now().UTC()
	return result, nil
}

func ownedSnapshotBackupClass(class, source *storagev1.StorageClass) bool {
	return class.Name != source.Name && source.UID != "" && class.UID != "" &&
		class.DeletionTimestamp == nil && class.Labels[temporarySnapshotSourceLabel] == string(source.UID) &&
		class.Provisioner == source.Provisioner && class.ReclaimPolicy != nil && *class.ReclaimPolicy == corev1.PersistentVolumeReclaimDelete
}

func (r *KubernetesClusterReader) DeleteSnapshotBackupStorage(ctx context.Context, source string, selection SnapshotStorageSelection) (StorageValidationResult, error) {
	result := StorageValidationResult{StorageClass: source, SourceOnly: true, StartedAt: time.Now().UTC()}
	driver, err := r.boundSnapshotDriver(ctx, selection.Namespace, selection.PVC, source)
	if err != nil {
		return result, err
	}
	classes := r.clientset.StorageV1().StorageClasses()
	business, err := classes.Get(ctx, source, metav1.GetOptions{})
	if err != nil {
		return result, err
	}
	name := selection.DeleteStorageClass
	class, err := classes.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return result, err
	}
	if !ownedSnapshotBackupClass(class, business) || class.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" || class.Annotations["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
		return result, fmt.Errorf("StorageClass %s is not an eligible HyperCDR managed backup class", name)
	}
	claims, err := r.clientset.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return result, err
	}
	for _, claim := range claims.Items {
		if claim.Spec.StorageClassName != nil && *claim.Spec.StorageClassName == name {
			return result, fmt.Errorf("StorageClass %s is referenced by PVC %s/%s", name, claim.Namespace, claim.Name)
		}
	}
	volumes, err := r.clientset.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return result, err
	}
	for _, volume := range volumes.Items {
		if volume.Spec.StorageClassName == name {
			return result, fmt.Errorf("StorageClass %s is referenced by PV %s", name, volume.Name)
		}
	}
	if err := classes.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &class.UID, ResourceVersion: &class.ResourceVersion}}); err != nil {
		return result, err
	}
	result.Driver, result.TemporaryStorageClass, result.Status, result.CompletedAt = driver, name, "deleted", time.Now().UTC()
	return result, nil
}
