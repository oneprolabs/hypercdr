package csi

import (
	"context"
	"fmt"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	velerov1 "github.com/velero-io/velero/pkg/apis/velero/v1"
)

func GetVolumeSnapshotClassWithPVFallback(ctx context.Context, provisioner string, backup *velerov1.Backup, pvc *corev1.PersistentVolumeClaim, log logrus.FieldLogger, client crclient.Client, policySnapshotClass string) (*snapshotv1.VolumeSnapshotClass, error) {
	if backup.Annotations["hypercdr.io/snapshot-storage-selection-v1"] == "true" {
		return getConfiguredSnapshotClass(ctx, backup, pvc, client)
	}
	selected, originalErr := GetVolumeSnapshotClass(ctx, provisioner, backup, pvc, log, client, policySnapshotClass)
	if originalErr == nil || !errors.Is(originalErr, ErrNoMatchingSnapshotDriver) {
		return selected, originalErr
	}
	if pvc.Spec.VolumeName == "" {
		return nil, errors.Wrapf(originalErr, "PVC %s/%s has no bound PV; CSI driver fallback unavailable", pvc.Namespace, pvc.Name)
	}
	volume := new(corev1.PersistentVolume)
	if err := client.Get(ctx, crclient.ObjectKey{Name: pvc.Spec.VolumeName}, volume); err != nil {
		return nil, errors.Wrapf(err, "CSI driver fallback for PVC %s/%s: read PV %s (StorageClass provisioner %s)", pvc.Namespace, pvc.Name, pvc.Spec.VolumeName, provisioner)
	}
	if volume.Spec.CSI == nil || volume.Spec.CSI.Driver == "" || volume.Spec.CSI.Driver == provisioner {
		return nil, errors.Wrapf(originalErr, "PV %s has no distinct CSI driver for fallback", volume.Name)
	}
	driver := volume.Spec.CSI.Driver
	classes := new(snapshotv1.VolumeSnapshotClassList)
	if err := client.List(ctx, classes); err != nil {
		return nil, errors.Wrap(err, "list VolumeSnapshotClasses for CSI driver fallback")
	}
	selected, err := selectSnapshotClassForPV(driver, provisioner, backup, pvc, classes, policySnapshotClass)
	if err != nil {
		return nil, errors.Wrapf(err, "PVC %s/%s (PV %s, StorageClass provisioner %s, actual CSI driver %s): snapshot class fallback failed; check explicit class settings and driver labels/defaults", pvc.Namespace, pvc.Name, volume.Name, provisioner, driver)
	}
	log.WithFields(logrus.Fields{"pvc": pvc.Namespace + "/" + pvc.Name, "pv": volume.Name, "provisioner": provisioner, "csiDriver": driver, "snapshotClass": selected.Name}).Info("Selected VolumeSnapshotClass using bound PV CSI driver fallback")
	return selected, nil
}

func selectSnapshotClassForPV(driver, provisioner string, backup *velerov1.Backup, pvc *corev1.PersistentVolumeClaim, classes *snapshotv1.VolumeSnapshotClassList, policySnapshotClass string) (*snapshotv1.VolumeSnapshotClass, error) {
	if _, specified := pvc.Annotations[velerov1.VolumeSnapshotClassDriverPVCAnnotation]; specified {
		return GetVolumeSnapshotClassFromPVCAnnotationsForDriver(pvc, driver, classes)
	}
	if selected, _ := GetVolumeSnapshotClassFromVolumePolicy(policySnapshotClass, driver, classes); selected != nil {
		return selected, nil
	}
	for _, name := range []string{driver, provisioner} {
		key := fmt.Sprintf("%s_%s", velerov1.VolumeSnapshotClassDriverBackupAnnotationPrefix, name)
		if className, specified := backup.Annotations[key]; specified {
			copy := pvc.DeepCopy()
			if copy.Annotations == nil {
				copy.Annotations = map[string]string{}
			}
			copy.Annotations[velerov1.VolumeSnapshotClassDriverPVCAnnotation] = className
			return GetVolumeSnapshotClassFromPVCAnnotationsForDriver(copy, driver, classes)
		}
	}
	for _, selector := range []string{"label", "default", "unique"} {
		var candidates []*snapshotv1.VolumeSnapshotClass
		for index := range classes.Items {
			candidate := &classes.Items[index]
			if candidate.Driver != driver {
				continue
			}
			_, labeled := candidate.Labels[velerov1.VolumeSnapshotClassSelectorLabel]
			isDefault := candidate.Annotations[velerov1.VolumeSnapshotClassKubernetesAnnotation] == "true"
			if selector == "unique" || selector == "label" && labeled || selector == "default" && isDefault {
				candidates = append(candidates, candidate)
			}
		}
		if len(candidates) == 1 {
			return candidates[0], nil
		}
		if len(candidates) > 1 {
			return nil, errors.Errorf("ambiguous %s snapshot classes for CSI driver %s: %d candidates; explicitly select one", selector, driver, len(candidates))
		}
	}
	return nil, errors.Errorf("no VolumeSnapshotClass for actual CSI driver %s", driver)
}

// A validated backup must use the actual bound driver and the precise class
// chosen by the Agent. Recheck PVC overrides because they can change after preflight.
func getConfiguredSnapshotClass(ctx context.Context, backup *velerov1.Backup, pvc *corev1.PersistentVolumeClaim, client crclient.Client) (*snapshotv1.VolumeSnapshotClass, error) {
	pv := new(corev1.PersistentVolume)
	if pvc.Spec.VolumeName == "" {
		return nil, errors.Errorf("PVC %s/%s has no bound PV for configured snapshot selection", pvc.Namespace, pvc.Name)
	}
	if err := client.Get(ctx, crclient.ObjectKey{Name: pvc.Spec.VolumeName}, pv); err != nil {
		return nil, errors.Wrap(err, "read PV for configured snapshot selection")
	}
	owner := pv.Spec.ClaimRef
	if pv.DeletionTimestamp != nil || pvc.UID == "" || owner == nil || owner.UID != pvc.UID || owner.Namespace != pvc.Namespace || owner.Name != pvc.Name || pv.Spec.CSI == nil || pv.Spec.CSI.Driver == "" {
		return nil, errors.Errorf("PV %s has no matching CSI binding for PVC %s/%s", pv.Name, pvc.Namespace, pvc.Name)
	}
	driver := pv.Spec.CSI.Driver
	name := backup.Annotations[fmt.Sprintf("%s_%s", velerov1.VolumeSnapshotClassDriverBackupAnnotationPrefix, driver)]
	if name == "" {
		return nil, errors.Errorf("Backup %s has no validated snapshot class for CSI driver %s", backup.Name, driver)
	}
	if override, ok := pvc.Annotations[velerov1.VolumeSnapshotClassDriverPVCAnnotation]; ok && override != name {
		return nil, errors.Errorf("PVC %s/%s overrides validated snapshot class %s", pvc.Namespace, pvc.Name, name)
	}
	selected := new(snapshotv1.VolumeSnapshotClass)
	if err := client.Get(ctx, crclient.ObjectKey{Name: name}, selected); err != nil {
		return nil, errors.Wrap(err, "read validated snapshot class")
	}
	if selected.DeletionTimestamp != nil || selected.Driver != driver {
		return nil, errors.Errorf("validated snapshot class %s no longer matches CSI driver %s", name, driver)
	}
	return selected, nil
}
