package csi

import (
	"context"
	"testing"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	velerov1 "github.com/velero-io/velero/pkg/apis/velero/v1"
	velerotest "github.com/velero-io/velero/pkg/test"
)

func TestSnapshotClassPVFallback(t *testing.T) {
	for _, scenario := range []string{"legacy", "everest", "pvc-explicit", "backup-explicit", "invalid-explicit", "ambiguous", "unbound", "missing-pv", "non-csi", "same-driver", "no-class", "forbidden"} {
		t.Run(scenario, func(t *testing.T) {
			class := &snapshotv1.VolumeSnapshotClass{ObjectMeta: metav1.ObjectMeta{Name: "disk-snapshot"}, Driver: "disk.csi.everest.io"}
			pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "test"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "disk"}}
			volume := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "disk"}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: class.Driver}}}}
			backup := &velerov1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "backup"}}
			objects := []runtime.Object{class, volume}
			provisioner := "everest-csi-provisioner"
			wantError := ""
			switch scenario {
			case "legacy":
				provisioner = class.Driver
				objects = []runtime.Object{class}
			case "pvc-explicit":
				pvc.Annotations = map[string]string{velerov1.VolumeSnapshotClassDriverPVCAnnotation: class.Name}
			case "backup-explicit":
				backup.Annotations = map[string]string{velerov1.VolumeSnapshotClassDriverBackupAnnotationPrefix + "_" + provisioner: class.Name}
			case "invalid-explicit":
				pvc.Annotations = map[string]string{velerov1.VolumeSnapshotClassDriverPVCAnnotation: "missing"}
				wantError = "missing"
			case "ambiguous":
				other := class.DeepCopy()
				other.Name = "second"
				objects = append(objects, other)
				wantError = "ambiguous"
			case "unbound":
				pvc.Spec.VolumeName = ""
				wantError = "no bound PV"
			case "missing-pv":
				objects = []runtime.Object{class}
				wantError = "read PV"
			case "non-csi":
				volume.Spec.CSI = nil
				wantError = "no distinct CSI driver"
			case "same-driver":
				volume.Spec.CSI.Driver = provisioner
				wantError = "no distinct CSI driver"
			case "no-class":
				objects = []runtime.Object{volume}
				wantError = "no VolumeSnapshotClass"
			case "forbidden":
				wantError = "forbidden"
			}
			var client crclient.Client = velerotest.NewFakeControllerRuntimeClient(t, objects...)
			if scenario == "forbidden" {
				client = &snapshotListForbiddenClient{Client: client}
			}
			selected, err := GetVolumeSnapshotClassWithPVFallback(context.Background(), provisioner, backup, pvc, logrus.New(), client, "")
			if wantError != "" {
				require.ErrorContains(t, err, wantError)
				require.Nil(t, selected)
				if scenario == "forbidden" {
					require.NotContains(t, err.Error(), "fallback")
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, class.Name, selected.Name)
		})
	}
}

type snapshotListForbiddenClient struct {
	crclient.Client
}

func (client *snapshotListForbiddenClient) List(context.Context, crclient.ObjectList, ...crclient.ListOption) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: "snapshot.storage.k8s.io", Resource: "volumesnapshotclasses"}, "", nil)
}

func TestConfiguredSnapshotSelectionUsesTheBoundDriverWithoutFallback(t *testing.T) {
	const driver = "disk.csi.everest.io"
	const provisioner = "everest-csi-provisioner"
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "data", UID: "claim"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "disk"}}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "disk"}, Spec: corev1.PersistentVolumeSpec{
		ClaimRef:               &corev1.ObjectReference{Namespace: "app", Name: "data", UID: pvc.UID},
		PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: driver}},
	}}
	wanted := &snapshotv1.VolumeSnapshotClass{ObjectMeta: metav1.ObjectMeta{Name: "wanted"}, Driver: driver}
	other := &snapshotv1.VolumeSnapshotClass{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Driver: provisioner}
	backup := &velerov1.Backup{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
		"hypercdr.io/snapshot-storage-selection-v1":                             "true",
		velerov1.VolumeSnapshotClassDriverBackupAnnotationPrefix + "_" + driver: wanted.Name,
	}}}
	client := velerotest.NewFakeControllerRuntimeClient(t, pv, wanted, other)
	selected, err := GetVolumeSnapshotClassWithPVFallback(context.Background(), provisioner, backup, pvc, logrus.New(), client, "")
	require.NoError(t, err)
	require.Equal(t, wanted.Name, selected.Name)
	pvc.Annotations = map[string]string{velerov1.VolumeSnapshotClassDriverPVCAnnotation: other.Name}
	_, err = GetVolumeSnapshotClassWithPVFallback(context.Background(), provisioner, backup, pvc, logrus.New(), client, "")
	require.ErrorContains(t, err, "overrides validated")
}
