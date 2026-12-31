package kube

import (
	"context"
	"encoding/json"
	"fmt"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"hypercdr-platform/agent/comm-agent/pkg/protocol"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (a *DynamicManifestApplier) PrepareSnapshotBackup(ctx context.Context, namespaces []string) (map[string]string, error) {
	return a.prepareSnapshotBackup(ctx, namespaces, nil, true, nil, nil, nil)
}

func (a *DynamicManifestApplier) PrepareSnapshotBackupForPVCs(ctx context.Context, namespaces, pvcNames []string) (map[string]string, error) {
	return a.prepareSnapshotBackup(ctx, namespaces, nil, true, nil, pvcNames, nil)
}

func (a *DynamicManifestApplier) PrepareSnapshotBackupWithPVCFilter(ctx context.Context, namespaces, pvcNames, excludedPVCNames []string) (map[string]string, error) {
	return a.prepareSnapshotBackup(ctx, namespaces, nil, true, nil, pvcNames, excludedPVCNames)
}

func (a *DynamicManifestApplier) PrepareConfiguredSnapshotBackup(ctx context.Context, namespaces []string, configurations []protocol.SnapshotStorageConfiguration, includePVCs bool, selector *protocol.LabelSelector) (map[string]string, error) {
	if configurations == nil {
		configurations = []protocol.SnapshotStorageConfiguration{}
	}
	return a.prepareSnapshotBackup(ctx, namespaces, configurations, includePVCs, selector, nil, nil)
}

func (a *DynamicManifestApplier) PrepareConfiguredSnapshotBackupForPVCs(ctx context.Context, namespaces []string, configurations []protocol.SnapshotStorageConfiguration, includePVCs bool, selector *protocol.LabelSelector, pvcNames []string) (map[string]string, error) {
	if configurations == nil {
		configurations = []protocol.SnapshotStorageConfiguration{}
	}
	return a.prepareSnapshotBackup(ctx, namespaces, configurations, includePVCs, selector, pvcNames, nil)
}

func (a *DynamicManifestApplier) PrepareConfiguredSnapshotBackupWithPVCFilter(ctx context.Context, namespaces []string, configurations []protocol.SnapshotStorageConfiguration, includePVCs bool, selector *protocol.LabelSelector, pvcNames, excludedPVCNames []string) (map[string]string, error) {
	if configurations == nil {
		configurations = []protocol.SnapshotStorageConfiguration{}
	}
	return a.prepareSnapshotBackup(ctx, namespaces, configurations, includePVCs, selector, pvcNames, excludedPVCNames)
}

func (a *DynamicManifestApplier) prepareSnapshotBackup(ctx context.Context, namespaces []string, configurations []protocol.SnapshotStorageConfiguration, includePVCs bool, selector *protocol.LabelSelector, pvcNames, excludedPVCNames []string) (map[string]string, error) {
	if len(namespaces) == 0 {
		return nil, fmt.Errorf("snapshot backup requires explicit namespaces")
	}
	configByStorage := map[[2]string]protocol.SnapshotStorageConfiguration{}
	for _, configuration := range configurations {
		configByStorage[[2]string{configuration.StorageClass, configuration.Driver}] = configuration
	}
	temporaryClasses := map[string]string{}
	usedByDriver := map[string]protocol.SnapshotStorageConfiguration{}
	var claimSelector string
	if selector != nil {
		kubeSelector := metav1.LabelSelector{MatchLabels: selector.MatchLabels}
		for _, rule := range selector.MatchExpressions {
			kubeSelector.MatchExpressions = append(kubeSelector.MatchExpressions, metav1.LabelSelectorRequirement{Key: rule.Key, Operator: metav1.LabelSelectorOperator(rule.Operator), Values: rule.Values})
		}
		parsed, err := metav1.LabelSelectorAsSelector(&kubeSelector)
		if err != nil {
			return nil, err
		}
		claimSelector = parsed.String()
	}
	var volumes []SnapshotVolumeRequirement
	selectedPVCs := map[string]bool{}
	for _, name := range pvcNames {
		selectedPVCs[name] = true
	}
	excludedPVCs := map[string]bool{}
	for _, name := range excludedPVCNames {
		excludedPVCs[name] = true
	}
	seen := map[string]bool{}
	for _, namespace := range namespaces {
		if namespace == "" || namespace == "*" || seen[namespace] {
			return nil, fmt.Errorf("invalid or duplicate snapshot namespace")
		}
		seen[namespace] = true
		if !includePVCs {
			continue
		}
		claims, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}).Namespace(namespace).List(ctx, metav1.ListOptions{LabelSelector: claimSelector})
		if err != nil {
			return nil, fmt.Errorf("read snapshot PVC inventory: %w", err)
		}
		if len(claims.Items) == 0 {
			continue
		}
		classes, err := a.client.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("read snapshot classes: %w", err)
		}
		for _, claim := range claims.Items {
			if pvcNames != nil && !selectedPVCs[claim.GetName()] {
				continue
			}
			if excludedPVCs[claim.GetName()] {
				continue
			}
			if claim.GetDeletionTimestamp() != nil {
				return nil, fmt.Errorf("snapshot PVC %s/%s is being deleted", namespace, claim.GetName())
			}
			pvName, _, _ := unstructured.NestedString(claim.Object, "spec", "volumeName")
			if pvName == "" {
				return nil, fmt.Errorf("snapshot PVC %s/%s is not bound", namespace, claim.GetName())
			}
			volume, err := a.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumes"}).Get(ctx, pvName, metav1.GetOptions{})
			if err != nil {
				return nil, fmt.Errorf("read snapshot PV: %w", err)
			}
			if volume.GetDeletionTimestamp() != nil {
				return nil, fmt.Errorf("snapshot PV %s is being deleted", pvName)
			}
			claimNamespace, _, _ := unstructured.NestedString(volume.Object, "spec", "claimRef", "namespace")
			claimName, _, _ := unstructured.NestedString(volume.Object, "spec", "claimRef", "name")
			if claimNamespace != namespace || claimName != claim.GetName() {
				return nil, fmt.Errorf("snapshot PV %s claim identity changed", pvName)
			}
			driver, _, _ := unstructured.NestedString(volume.Object, "spec", "csi", "driver")
			if driver == "" {
				return nil, fmt.Errorf("snapshot PVC %s/%s is not CSI-backed", namespace, claim.GetName())
			}
			selected := claim.GetAnnotations()["velero.io/csi-volumesnapshot-class"]
			var configuration protocol.SnapshotStorageConfiguration
			if configurations != nil {
				storage, _, _ := unstructured.NestedString(claim.Object, "spec", "storageClassName")
				volumeClass, _, _ := unstructured.NestedString(volume.Object, "spec", "storageClassName")
				configuration = configByStorage[[2]string{storage, driver}]
				if configuration.SnapshotClass == "" || storage != volumeClass {
					return nil, fmt.Errorf("PVC %s/%s requires saved snapshot storage for class %s and CSI driver %s", namespace, claim.GetName(), storage, driver)
				}
				if _, specified := claim.GetAnnotations()["velero.io/csi-volumesnapshot-class"]; specified && selected != configuration.SnapshotClass {
					return nil, fmt.Errorf("PVC %s/%s overrides saved snapshot class %s", namespace, claim.GetName(), configuration.SnapshotClass)
				}
				if previous, ok := usedByDriver[driver]; ok && previous.SnapshotClass != configuration.SnapshotClass {
					return nil, fmt.Errorf("storage classes %s and %s select different snapshot classes for CSI driver %s", previous.StorageClass, storage, driver)
				}
				usedByDriver[driver] = configuration
				target := configuration.TemporaryStorageClass
				if target == "" {
					target = storage
				}
				if previous := temporaryClasses[storage]; previous != "" && previous != target {
					return nil, fmt.Errorf("storage class %s has multiple temporary volume classes in this Backup", storage)
				}
				if configuration.TemporaryFingerprint != "" {
					if err := a.checkTemporaryStorageFingerprint(ctx, storage, target, configuration.TemporaryFingerprint); err != nil {
						return nil, err
					}
				}
				temporaryClasses[storage] = target
				selected = configuration.SnapshotClass
			}
			var matches []string
			for _, class := range classes.Items {
				classDriver, _, _ := unstructured.NestedString(class.Object, "driver")
				if class.GetDeletionTimestamp() == nil && classDriver == driver && (selected == "" || selected == class.GetName()) {
					if configurations != nil {
						err := a.checkSnapshotStorageFingerprint(ctx, configuration, &class)
						if err != nil {
							return nil, err
						}
					}
					matches = append(matches, class.GetName())
				}
			}
			if len(matches) != 1 {
				return nil, fmt.Errorf("snapshot PVC %s/%s requires one explicit driver-matching snapshot class; found %d", namespace, claim.GetName(), len(matches))
			}
			volumes = append(volumes, SnapshotVolumeRequirement{Namespace: namespace, Name: claim.GetName(), UID: string(claim.GetUID()), Class: matches[0]})
		}
	}
	inventory := protocol.SnapshotBackupInventory{Namespaces: append([]string(nil), namespaces...), Volumes: []protocol.ConsistencyVolume{}}
	for _, volume := range volumes {
		inventory.Volumes = append(inventory.Volumes, protocol.ConsistencyVolume{Namespace: volume.Namespace, Name: volume.Name, UID: volume.UID, SnapshotClass: volume.Class})
	}
	annotations := map[string]string{}
	if len(volumes) > 0 {
		var err error
		annotations, err = a.ResolveConsistencySnapshotClassAnnotations(ctx, volumes)
		if err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(inventory)
	if err != nil {
		return nil, err
	}
	if configurations != nil {
		annotations[protocol.SnapshotStorageSelectionAnnotation] = "true"
		encoded, err := json.Marshal(temporaryClasses)
		if err != nil {
			return nil, err
		}
		annotations[protocol.SnapshotTemporaryStorageAnnotation] = string(encoded)
	}
	annotations[protocol.SnapshotInventoryAnnotation] = string(encoded)
	return annotations, nil
}

func (a *DynamicManifestApplier) checkSnapshotStorageFingerprint(ctx context.Context, configuration protocol.SnapshotStorageConfiguration, snapshot *unstructured.Unstructured) error {
	storage, err := a.client.Resource(schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}).Get(ctx, configuration.StorageClass, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read saved storage class %s: %w", configuration.StorageClass, err)
	}
	var class storagev1.StorageClass
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(storage.Object, &class); err != nil {
		return err
	}
	fingerprint, err := snapshotStorageFingerprint(&class, snapshot)
	if err != nil || class.DeletionTimestamp != nil || fingerprint != configuration.Fingerprint {
		return fmt.Errorf("snapshot storage for class %s and CSI driver %s changed; check and save it again", configuration.StorageClass, configuration.Driver)
	}
	return nil
}

func (a *DynamicManifestApplier) checkTemporaryStorageFingerprint(ctx context.Context, source, target, fingerprint string) error {
	storage, err := a.client.Resource(backupStorageClasses).Get(ctx, target, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read dedicated temporary storage class %s for %s: %w", target, source, err)
	}
	var class storagev1.StorageClass
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(storage.Object, &class); err != nil {
		return err
	}
	if class.DeletionTimestamp != nil || temporaryStorageFingerprint(&class) != fingerprint {
		return fmt.Errorf("temporary storage class %s for %s changed; check and save it again", target, source)
	}
	return nil
}
