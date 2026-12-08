package volumehelper

import (
	"fmt"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vmware-tanzu/velero/internal/resourcepolicies"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
	"github.com/vmware-tanzu/velero/pkg/kuberesource"
	velerotest "github.com/vmware-tanzu/velero/pkg/test"
	vhutil "github.com/vmware-tanzu/velero/pkg/util/volumehelper"
)

func TestHyperCDRTaskModeOverridesPodAnnotations(t *testing.T) {
	for _, action := range []string{"snapshot", "fs-backup"} {
		for _, hint := range []string{"", "backup.velero.io/backup-volumes", "backup.velero.io/backup-volumes-excludes"} {
			t.Run(action+"/"+hint, func(t *testing.T) {
				vol := corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "claim"}}}
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "writer", Namespace: "app", Annotations: nil}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{vol}}}
				if hint != "" {
					pod.Annotations = map[string]string{hint: "data"}
				}
				original := pod.DeepCopy()
				peer := pod.DeepCopy()
				peer.Name = "peer"
				pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "claim", Namespace: "app"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
				pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv"}, Spec: corev1.PersistentVolumeSpec{ClaimRef: &corev1.ObjectReference{Name: "claim", Namespace: "app"}, PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "test.csi", VolumeHandle: "disk"}}}}
				cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy", Namespace: "agent"}, Data: map[string]string{"policy.yaml": fmt.Sprintf("version: v1\nvolumePolicies:\n- conditions: {}\n  action:\n    type: %s\n", action)}}
				client := velerotest.NewFakeControllerRuntimeClient(t, pod, peer, pvc, pv, cm)
				backup := velerov1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "agent"}, Spec: velerov1.BackupSpec{ResourcePolicy: &corev1.TypedLocalObjectReference{Kind: "configmap", Name: "policy"}, SnapshotVolumes: ptr.To(action == "snapshot"), DefaultVolumesToFsBackup: ptr.To(action == "fs-backup")}}
				policy, err := resourcepolicies.GetResourcePoliciesFromBackup(backup, client, logrus.StandardLogger())
				require.NoError(t, err)
				server, err := NewVolumeHelperImplWithNamespaces(policy, backup.Spec.SnapshotVolumes, logrus.StandardLogger(), client, action == "fs-backup", false, []string{"app"})
				require.NoError(t, err)
				plugin, err := NewVolumeHelperImplWithCache(backup, client, logrus.StandardLogger(), nil)
				require.NoError(t, err)
				obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pvc)
				require.NoError(t, err)
				for _, helper := range []vhutil.VolumeHelper{server, plugin} {
					snapshot, err := helper.ShouldPerformSnapshot(&unstructured.Unstructured{Object: obj}, kuberesource.PersistentVolumeClaims)
					require.NoError(t, err)
					require.Equal(t, action == "snapshot", snapshot)
					fs, err := helper.ShouldPerformFSBackup(vol, *pod)
					require.NoError(t, err)
					require.Equal(t, action == "fs-backup", fs)
				}
				stored := &corev1.Pod{}
				require.NoError(t, client.Get(t.Context(), crclient.ObjectKeyFromObject(pod), stored))
				require.Equal(t, original.Annotations, stored.Annotations)
			})
		}
	}
}
