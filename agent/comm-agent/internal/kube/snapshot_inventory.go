package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (r *KubernetesClusterReader) ReadSnapshotVolumePrerequisites(ctx context.Context, namespace string) ([]NamedCapability, error) {
	if namespace == "" || namespace == "*" {
		return nil, fmt.Errorf("snapshot inventory requires an explicit namespace")
	}
	claims, err := r.clientset.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list snapshot PVC inventory: %w", err)
	}
	var classes []unstructured.Unstructured
	var classErr error
	if r.dynamic == nil {
		classErr = fmt.Errorf("snapshot API client unavailable")
	} else {
		list, err := r.dynamic.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}).List(ctx, metav1.ListOptions{})
		classErr = err
		if err == nil {
			classes = list.Items
		}
	}
	storageClasses := map[string]*storagev1.StorageClass{}
	if len(claims.Items) > 0 && len(classes) > 0 {
		if list, err := r.clientset.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); err == nil {
			for index := range list.Items {
				class := &list.Items[index]
				storageClasses[class.Name] = class
			}
		}
	}
	items := make([]NamedCapability, 0, len(claims.Items))
	for _, claim := range claims.Items {
		fields := map[string]string{"namespace": namespace, "uid": string(claim.UID), "status": "unknown", "reasonCode": "pvc-not-ready", "reason": "PVC is not bound or is being deleted", "verification": "read-only-prerequisites"}
		item := NamedCapability{Type: "CSISnapshotVolumePrerequisite", Name: claim.Name, Fields: fields}
		if claim.UID != "" && claim.DeletionTimestamp == nil && claim.Status.Phase == corev1.ClaimBound && claim.Spec.VolumeName != "" {
			volume, err := r.clientset.CoreV1().PersistentVolumes().Get(ctx, claim.Spec.VolumeName, metav1.GetOptions{})
			switch {
			case err != nil:
				fields["reasonCode"] = "pv-read-failed"
				fields["status"], fields["reason"] = "error", "Cannot read bound PV"
			case volume.DeletionTimestamp != nil || volume.Spec.ClaimRef == nil || volume.Spec.ClaimRef.UID != claim.UID || volume.Spec.ClaimRef.Namespace != namespace || volume.Spec.ClaimRef.Name != claim.Name:
				fields["reasonCode"] = "pv-identity-mismatch"
				fields["reason"] = "Bound PV identity does not match the current PVC"
			case volume.Spec.CSI == nil || volume.Spec.CSI.Driver == "":
				fields["reasonCode"] = "non-csi-volume"
				fields["status"], fields["reason"] = "unsupported", "Bound PV is not CSI-backed"
			default:
				item.Driver = volume.Spec.CSI.Driver
				fields["storageClass"] = volume.Spec.StorageClassName
				switch {
				case apierrors.IsNotFound(classErr):
					fields["reasonCode"] = "snapshot-api-missing"
					fields["status"], fields["reason"] = "unsupported", "Install compatible snapshot APIs, controller and a driver-matching VolumeSnapshotClass"
				case classErr != nil:
					fields["reasonCode"] = "snapshot-class-read-failed"
					fields["status"], fields["reason"] = "error", "Cannot read snapshot classes; check API availability and Agent permissions"
				default:
					var matches []string
					selected, explicit := claim.Annotations["velero.io/csi-volumesnapshot-class"]
					for _, class := range classes {
						driver, _, _ := unstructured.NestedString(class.Object, "driver")
						if class.GetDeletionTimestamp() == nil && driver == item.Driver && (!explicit || selected == class.GetName()) {
							matches = append(matches, class.GetName())
						}
					}
					sort.Strings(matches)
					candidates := map[string]string{}
					if storage := volume.Spec.StorageClassName; storage != "" {
						storageClass := storageClasses[storage]
						if storageClass != nil && storageClass.DeletionTimestamp == nil {
							fields["provisioner"] = storageClass.Provisioner
							if storageClass.ReclaimPolicy != nil && *storageClass.ReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
								fields["requiresBackupStorageClass"] = "true"
							}
							parameters, _ := json.Marshal(storageClass.Parameters)
							fields["storageClassParameters"] = string(parameters)
							temporary := map[string]string{}
							existing := map[string]string{}
							backupDetails := map[string]struct {
								Parameters map[string]string `json:"parameters"`
								Owned      bool              `json:"owned"`
								CreatedAt  metav1.Time       `json:"createdAt"`
							}{}
							for _, candidate := range storageClasses {
								if eligibleExistingSnapshotClass(candidate, storageClass, item.Driver) {
									existing[candidate.Name] = temporaryStorageFingerprint(candidate)
									temporary[candidate.Name] = existing[candidate.Name]
									backupDetails[candidate.Name] = struct {
										Parameters map[string]string `json:"parameters"`
										Owned      bool              `json:"owned"`
										CreatedAt  metav1.Time       `json:"createdAt"`
									}{candidate.Parameters, ownedSnapshotBackupClass(candidate, storageClass), candidate.CreationTimestamp}
								}
								if candidate.DeletionTimestamp == nil && candidate.Labels[temporarySnapshotSourceLabel] == string(storageClass.UID) && storageClass.UID != "" {
									temporary[candidate.Name] = temporaryStorageFingerprint(candidate)
								}
							}
							encodedTemporary, _ := json.Marshal(temporary)
							fields["temporaryStorageCandidates"] = string(encodedTemporary)
							encodedExisting, _ := json.Marshal(existing)
							fields["existingTemporaryClasses"] = string(encodedExisting)
							encodedDetails, _ := json.Marshal(backupDetails)
							fields["backupStorageClassDetails"] = string(encodedDetails)
							for index := range classes {
								class := &classes[index]
								policy, _, _ := unstructured.NestedString(class.Object, "deletionPolicy")
								if policy != "Delete" || !slices.Contains(matches, class.GetName()) {
									continue
								}
								if fingerprint, err := snapshotStorageFingerprint(storageClass, class); err == nil {
									candidates[class.GetName()] = fingerprint
								}
							}
						}
					}
					if len(matches) > 0 && len(candidates) == 0 {
						fields["snapshotStorageReason"] = "Check that the business StorageClass is available and use a driver-matching VolumeSnapshotClass with Delete policy."
					}
					encoded, _ := json.Marshal(candidates)
					fields["snapshotStorageCandidates"] = string(encoded)
					switch len(matches) {
					case 0:
						fields["reasonCode"] = "snapshot-class-missing"
						fields["status"], fields["reason"] = "unsupported", "Configure a snapshot class matching the bound PV CSI driver and any PVC override"
					case 1:
						fields["reasonCode"] = "prerequisites-configured"
						fields["status"], fields["snapshotClass"], fields["reason"] = "configured", matches[0], "Read-only prerequisites match; snapshot creation and application consistency are not verified"
					default:
						fields["reasonCode"] = "snapshot-class-ambiguous"
						fields["reason"] = "Multiple matching snapshot classes; explicitly select one before backup"
					}
				}
			}
		}
		if item.Driver == "" && claim.Spec.StorageClassName != nil {
			fields["storageClass"] = *claim.Spec.StorageClassName
		}
		items = append(items, item)
	}
	sort.Slice(items, func(left, right int) bool { return items[left].Name < items[right].Name })
	return items, nil
}
