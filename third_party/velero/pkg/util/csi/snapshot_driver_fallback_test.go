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

	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
	velerotest "github.com/vmware-tanzu/velero/pkg/test"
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
			selected, err := GetVolumeSnapshotClassWithPVFallback(provisioner, backup, pvc, logrus.New(), client)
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
