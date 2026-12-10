package controller

import (
	"context"
	"testing"

	snapshotfake "github.com/kubernetes-csi/external-snapshotter/client/v8/clientset/versioned/fake"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"

	velerov2alpha1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v2alpha1"
)

func TestUploadCleanupRecordsPVBeforeDeletingClaim(t *testing.T) {
	ctx := context.Background()
	upload := &velerov2alpha1.DataUpload{ObjectMeta: metav1.ObjectMeta{
		Name: "temp-upload", Namespace: "velero", UID: "upload-uid", Annotations: map[string]string{},
	}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Name: upload.Name, Namespace: upload.Namespace, UID: "claim-uid",
		OwnerReferences: []metav1.OwnerReference{{Name: upload.Name, UID: upload.UID, Controller: ptr.To(true)}},
	}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "temp-pv"}}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "temp-pv"},
		Spec: corev1.PersistentVolumeSpec{ClaimRef: &corev1.ObjectReference{UID: pvc.UID}, PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain}}
	kube := fake.NewSimpleClientset(pvc, pv)
	r := &DataUploadReconciler{kubeClient: kube, csiSnapshotClient: snapshotfake.NewSimpleClientset().SnapshotV1()}

	detail, err := r.cleanupUploadResources(ctx, upload)
	require.NoError(t, err)
	require.Contains(t, detail, "Recorded temporary PV")
	require.Equal(t, pv.Name, upload.Annotations[uploadCleanupPV])
	_, err = kube.CoreV1().PersistentVolumeClaims(pvc.Namespace).Get(ctx, pvc.Name, metav1.GetOptions{})
	require.NoError(t, err)

	_, err = r.cleanupUploadResources(ctx, upload)
	require.NoError(t, err)
	_, err = kube.CoreV1().PersistentVolumeClaims(pvc.Namespace).Get(ctx, pvc.Name, metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err))
	detail, err = r.cleanupUploadResources(ctx, upload)
	require.NoError(t, err)
	require.Contains(t, detail, "Waiting for CSI to reclaim temporary PV")
}

func TestUploadCleanupPreservesForeignClaim(t *testing.T) {
	ctx := context.Background()
	upload := &velerov2alpha1.DataUpload{ObjectMeta: metav1.ObjectMeta{Name: "upload", Namespace: "velero", UID: "upload-uid"}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: upload.Name, Namespace: upload.Namespace}}
	kube := fake.NewSimpleClientset(pvc)
	r := &DataUploadReconciler{kubeClient: kube}
	_, err := r.cleanupUploadResources(ctx, upload)
	require.ErrorContains(t, err, "cannot verify ownership")
	_, err = kube.CoreV1().PersistentVolumeClaims(pvc.Namespace).Get(ctx, pvc.Name, metav1.GetOptions{})
	require.NoError(t, err)
}
