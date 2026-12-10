package controller

import (
	"context"
	"fmt"
	"time"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	velerov2alpha1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v2alpha1"
	"github.com/vmware-tanzu/velero/pkg/exposer"
)

const (
	uploadCleanupStatus = "hypercdr.io/temporary-cleanup-status"
	uploadCleanupDetail = "hypercdr.io/temporary-cleanup-detail"
	uploadCleanupPV     = "hypercdr.io/temporary-cleanup-pv"
)

func managedCSIUpload(du *velerov2alpha1.DataUpload) bool {
	return du.Labels["hypercdr.io/managed-by"] == "hypercdr" && du.Spec.SnapshotType == velerov2alpha1.SnapshotTypeCSI && du.UID != ""
}

func (r *DataUploadReconciler) reconcileUploadCleanup(ctx context.Context, du *velerov2alpha1.DataUpload, log logrus.FieldLogger) (ctrl.Result, error) {
	old := du.DeepCopy()
	if du.Annotations == nil {
		du.Annotations = make(map[string]string)
	}
	detail, err := r.cleanupUploadResources(ctx, du)
	status := "completed"
	result := ctrl.Result{}
	switch {
	case err != nil:
		status, detail = "failed", err.Error()
		log.WithError(err).Warn("temporary upload cleanup will retry")
	case detail != "":
		status = "pending"
	}
	if status != "completed" {
		result.RequeueAfter = 30 * time.Second
	}
	du.Annotations[uploadCleanupStatus] = status
	du.Annotations[uploadCleanupDetail] = detail
	if old.Annotations[uploadCleanupPV] == du.Annotations[uploadCleanupPV] &&
		old.Annotations[uploadCleanupStatus] == status && old.Annotations[uploadCleanupDetail] == detail {
		return result, nil
	}
	return result, r.client.Patch(ctx, du, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{}))
}

func (r *DataUploadReconciler) cleanupUploadResources(ctx context.Context, du *velerov2alpha1.DataUpload) (string, error) {
	core := r.kubeClient.CoreV1()
	pods := core.Pods(du.Namespace)
	pod, err := pods.Get(ctx, du.Name, metav1.GetOptions{})
	if err == nil {
		if !metav1.IsControlledBy(pod, du) {
			return "", fmt.Errorf("cannot verify ownership of temporary Pod %s", du.Name)
		}
		if pod.Spec.NodeName != "" && pod.Spec.NodeName != r.nodeName {
			return "Waiting for the node that owns temporary Pod " + pod.Name, nil
		}
		err = pods.Delete(ctx, pod.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}})
		return "Waiting for temporary Pod " + pod.Name + " to stop", ignoreMissingCleanupObject(err)
	}
	if !apierrors.IsNotFound(err) {
		return "", err
	}

	claims := core.PersistentVolumeClaims(du.Namespace)
	pvc, err := claims.Get(ctx, du.Name, metav1.GetOptions{})
	if err == nil {
		if !metav1.IsControlledBy(pvc, du) {
			return "", fmt.Errorf("cannot verify ownership of temporary PVC %s", du.Name)
		}
		if pvName := pvc.Spec.VolumeName; pvName != "" {
			// Record the bound PV before deleting the PVC.
			if du.Annotations[uploadCleanupPV] != pvName {
				du.Annotations[uploadCleanupPV] = pvName
				return "Recorded temporary PV " + pvName, nil
			}
			pv, err := core.PersistentVolumes().Get(ctx, pvName, metav1.GetOptions{})
			if err == nil {
				if pv.Spec.ClaimRef == nil || pv.Spec.ClaimRef.UID != pvc.UID {
					return "", fmt.Errorf("cannot verify ownership of temporary PV %s", pvName)
				}
				if pv.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
					pv.Spec.PersistentVolumeReclaimPolicy = corev1.PersistentVolumeReclaimDelete
					if _, err = core.PersistentVolumes().Update(ctx, pv, metav1.UpdateOptions{}); err != nil {
						return "", err
					}
				}
			} else if !apierrors.IsNotFound(err) {
				return "", err
			}
		}
		err = claims.Delete(ctx, pvc.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pvc.UID}})
		return "Waiting for temporary PVC " + pvc.Name + " to be reclaimed", ignoreMissingCleanupObject(err)
	}
	if !apierrors.IsNotFound(err) {
		return "", err
	}
	if pvName := du.Annotations[uploadCleanupPV]; pvName != "" {
		if _, err := core.PersistentVolumes().Get(ctx, pvName, metav1.GetOptions{}); err == nil {
			return "Waiting for CSI to reclaim temporary PV " + pvName, nil
		} else if !apierrors.IsNotFound(err) {
			return "", err
		}
	}

	snapshots := r.csiSnapshotClient.VolumeSnapshots(du.Namespace)
	snapshot, err := snapshots.Get(ctx, du.Name, metav1.GetOptions{})
	if err == nil {
		if snapshot.Annotations[exposer.SnapshotUploadUID] != string(du.UID) {
			return "", fmt.Errorf("cannot verify ownership of temporary snapshot %s", du.Name)
		}
		err = snapshots.Delete(ctx, snapshot.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &snapshot.UID}})
		return "Waiting for CSI to reclaim temporary snapshot " + snapshot.Name, ignoreMissingCleanupObject(err)
	}
	if !apierrors.IsNotFound(err) {
		return "", err
	}
	content, err := r.csiSnapshotClient.VolumeSnapshotContents().Get(ctx, du.Name, metav1.GetOptions{})
	if err == nil {
		if content.Annotations[exposer.SnapshotUploadUID] != string(du.UID) ||
			content.Spec.VolumeSnapshotRef.Namespace != du.Namespace || content.Spec.DeletionPolicy != snapshotv1.VolumeSnapshotContentDelete {
			return "", fmt.Errorf("cannot verify reclaimable snapshot content %s", du.Name)
		}
		err = r.csiSnapshotClient.VolumeSnapshotContents().Delete(ctx, content.Name, metav1.DeleteOptions{
			Preconditions: &metav1.Preconditions{UID: &content.UID},
		})
		return "Waiting for CSI to reclaim temporary snapshot content " + content.Name, ignoreMissingCleanupObject(err)
	}
	return "", ignoreMissingCleanupObject(err)
}

func ignoreMissingCleanupObject(err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
