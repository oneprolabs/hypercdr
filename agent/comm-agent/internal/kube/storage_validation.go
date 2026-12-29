package kube

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
)

func storageValidationNamespaceDeletionError(namespace *corev1.Namespace, err error) error {
	var blockers []string
	for _, condition := range namespace.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		detail := condition.Message
		if detail == "" {
			detail = condition.Reason
		}
		blockers = append(blockers, fmt.Sprintf("%s: %s", condition.Type, detail))
	}
	if len(blockers) > 0 {
		return fmt.Errorf("waiting for namespace %q deletion (%s): %w", namespace.Name, strings.Join(blockers, ". "), err)
	}
	return fmt.Errorf("waiting for namespace %q deletion: %w", namespace.Name, err)
}

type StorageValidationStage struct {
	Name           string    `json:"name"`
	StartedAt      time.Time `json:"startedAt"`
	DurationMillis int64     `json:"durationMillis"`
	Error          string    `json:"error,omitempty"`
}

type StorageValidationResult struct {
	TemporaryFingerprint  string                   `json:"temporaryFingerprint,omitempty"`
	SourceOnly            bool                     `json:"sourceOnly,omitempty"`
	StorageClass          string                   `json:"storageClass"`
	TemporaryStorageClass string                   `json:"temporaryStorageClass"`
	Driver                string                   `json:"driver,omitempty"`
	StorageClassUID       string                   `json:"storageClassUid,omitempty"`
	SnapshotClassUID      string                   `json:"snapshotClassUid,omitempty"`
	SnapshotClass         string                   `json:"snapshotClass"`
	ReadOnly              bool                     `json:"readOnly"`
	Status                string                   `json:"status"`
	Fingerprint           string                   `json:"fingerprint,omitempty"`
	StartedAt             time.Time                `json:"startedAt"`
	CompletedAt           time.Time                `json:"completedAt"`
	Stages                []StorageValidationStage `json:"stages"`
	Error                 string                   `json:"error,omitempty"`
	CleanupError          string                   `json:"cleanupError,omitempty"`
}

func (r *KubernetesClusterReader) ValidateStorageClass(ctx context.Context, agentNamespace, source, runID, image string) (result StorageValidationResult) {
	return r.validateStorageClass(ctx, agentNamespace, source, runID, image, false, nil, nil)
}

func (r *KubernetesClusterReader) ValidateSourceStorageClass(ctx context.Context, agentNamespace, source, runID, image string) StorageValidationResult {
	return r.validateStorageClass(ctx, agentNamespace, source, runID, image, true, nil, nil)
}

func (r *KubernetesClusterReader) ValidateSnapshotStorage(ctx context.Context, agentNamespace, source, runID, image string, selection SnapshotStorageSelection, report func(string, []StorageValidationStage)) StorageValidationResult {
	return r.validateStorageClass(ctx, agentNamespace, source, runID, image, true, &selection, report)
}

func (r *KubernetesClusterReader) validateStorageClass(ctx context.Context, agentNamespace, source, runID, image string, sourceOnly bool, selection *SnapshotStorageSelection, report func(string, []StorageValidationStage)) (result StorageValidationResult) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	result = StorageValidationResult{StorageClass: source, TemporaryStorageClass: source, Status: "failed", StartedAt: time.Now().UTC(), Stages: []StorageValidationStage{}}
	result.SourceOnly = sourceOnly
	probeStorageClass := source
	defer func() { result.CompletedAt = time.Now().UTC() }()
	stage := func(name string, operation func() error) bool {
		if report != nil {
			report(name, result.Stages)
		}
		started := time.Now().UTC()
		err := operation()
		entry := StorageValidationStage{Name: name, StartedAt: started, DurationMillis: time.Since(started).Milliseconds()}
		if err != nil {
			entry.Error = err.Error()
			result.Error = name + ": " + err.Error()
		}
		result.Stages = append(result.Stages, entry)
		return err == nil
	}
	if !stage("prerequisites", func() error {
		if r.dynamic == nil || source == "" || runID == "" || image == "" {
			return fmt.Errorf("snapshot client, source class, run identity and test image are required")
		}
		class, err := r.clientset.StorageV1().StorageClasses().Get(ctx, source, metav1.GetOptions{})
		if err != nil {
			return err
		}
		driver := class.Provisioner
		if selection != nil {
			if class.DeletionTimestamp != nil {
				return fmt.Errorf("storage class %s is being deleted", source)
			}
			driver, err = r.boundSnapshotDriver(ctx, selection.Namespace, selection.PVC, source)
			if err != nil {
				return err
			}
		}
		sourceRequiresBackupClass := class.ReclaimPolicy != nil && *class.ReclaimPolicy != corev1.PersistentVolumeReclaimDelete
		if sourceRequiresBackupClass && (selection == nil || (selection.TemporaryParameters == nil && selection.ExistingTemporaryClass == "")) {
			return fmt.Errorf("business StorageClass %s uses %s; select a backup StorageClass with Delete reclaim policy for the test volumes", source, *class.ReclaimPolicy)
		}
		result.Driver = driver
		if !sourceOnly {
			configuration, err := r.clientset.CoreV1().ConfigMaps(agentNamespace).Get(ctx, "node-agent-config", metav1.GetOptions{})
			if err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			if err == nil {
				var settings struct {
					BackupPVC map[string]struct {
						StorageClass string `json:"storageClass"`
						ReadOnly     bool   `json:"readOnly"`
					} `json:"backupPVC"`
				}
				if err := json.Unmarshal([]byte(configuration.Data["node-agent-config.json"]), &settings); err != nil {
					return fmt.Errorf("invalid node-agent configuration: %w", err)
				}
				if mapping, found := settings.BackupPVC[source]; found {
					if mapping.StorageClass != "" {
						result.TemporaryStorageClass = mapping.StorageClass
					}
					result.ReadOnly = mapping.ReadOnly
				}
			}
		}
		temporary, err := r.clientset.StorageV1().StorageClasses().Get(ctx, result.TemporaryStorageClass, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if temporary.Provisioner != class.Provisioner {
			return fmt.Errorf("temporary storage class uses a different CSI driver")
		}
		classes, err := r.dynamic.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		var snapshot *unstructured.Unstructured
		for index := range classes.Items {
			candidate := &classes.Items[index]
			candidateDriver, _, _ := unstructured.NestedString(candidate.Object, "driver")
			if candidateDriver != driver || candidate.GetDeletionTimestamp() != nil || (selection != nil && selection.SnapshotClass != "" && candidate.GetName() != selection.SnapshotClass) {
				continue
			}
			if snapshot != nil {
				return fmt.Errorf("multiple matching snapshot classes; explicit selection required")
			}
			snapshot = candidate
		}
		if snapshot == nil {
			return fmt.Errorf("no matching VolumeSnapshotClass for CSI driver %s", driver)
		}
		policy, _, _ := unstructured.NestedString(snapshot.Object, "deletionPolicy")
		if policy != "Delete" {
			return fmt.Errorf("test requires a Delete snapshot class to avoid retaining test storage")
		}
		if selection != nil && selection.TemporaryParameters != nil {
			temporary, err = r.prepareSnapshotTemporaryStorage(ctx, class, *selection.TemporaryParameters, "")
			if err != nil {
				return err
			}
			result.TemporaryStorageClass = temporary.Name
			result.TemporaryFingerprint = temporaryStorageFingerprint(temporary)
		}
		if selection != nil && selection.ExistingTemporaryClass != "" {
			if selection.TemporaryParameters != nil {
				return fmt.Errorf("choose an existing temporary StorageClass or supply parameters for a new one")
			}
			temporary, err = r.clientset.StorageV1().StorageClasses().Get(ctx, selection.ExistingTemporaryClass, metav1.GetOptions{})
			if err != nil {
				return err
			}
			if !eligibleExistingSnapshotClass(temporary, class, driver) {
				return fmt.Errorf("backup StorageClass %s must match the source provisioner %s or CSI driver %s and use Delete reclaim policy", temporary.Name, class.Provisioner, driver)
			}
			result.TemporaryStorageClass = temporary.Name
			result.TemporaryFingerprint = temporaryStorageFingerprint(temporary)
		}
		if temporary.ReclaimPolicy != nil && *temporary.ReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
			return fmt.Errorf("test volumes require a backup StorageClass with Delete reclaim policy")
		}
		if sourceRequiresBackupClass {
			probeStorageClass = temporary.Name
		}
		result.SnapshotClass = snapshot.GetName()
		if selection != nil {
			result.StorageClassUID, result.SnapshotClassUID = string(class.UID), string(snapshot.GetUID())
			result.Fingerprint, err = snapshotStorageFingerprint(class, snapshot)
			return err
		}
		result.Fingerprint, err = r.storageValidationFingerprintForMode(ctx, agentNamespace, source, sourceOnly)
		return err
	}) {
		return
	}
	digest := sha256.Sum256([]byte(runID + ":" + source))
	namespace := "hcdr-storage-validation-" + hex.EncodeToString(digest[:8])
	labels := map[string]string{"hypercdr.io/storage-validation": hex.EncodeToString(digest[:8])}
	var owned *corev1.Namespace
	if !stage("create-isolated-namespace", func() error {
		var err error
		owned, err = r.clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Labels: labels, Annotations: map[string]string{"hypercdr.io/storage-validation-run": runID}}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			existing, readErr := r.clientset.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
			if readErr != nil {
				return readErr
			}
			if existing.Labels["hypercdr.io/storage-validation"] != labels["hypercdr.io/storage-validation"] || existing.Annotations["hypercdr.io/storage-validation-run"] != runID {
				return fmt.Errorf("namespace collision: refusing to modify resources not owned by this validation")
			}
			owned = existing
			return nil
		}
		return err
	}) {
		return
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		stage("cleanup", func() error {
			err := r.clientset.CoreV1().Namespaces().Delete(cleanupCtx, namespace, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &owned.UID}})
			if err == nil || apierrors.IsNotFound(err) {
				var lastNamespace *corev1.Namespace
				err = wait.PollUntilContextCancel(cleanupCtx, time.Second, true, func(check context.Context) (bool, error) {
					current, err := r.clientset.CoreV1().Namespaces().Get(check, namespace, metav1.GetOptions{})
					if apierrors.IsNotFound(err) {
						return true, nil
					}
					if err == nil {
						if current.UID != owned.UID {
							return true, nil
						}
						lastNamespace = current
					}
					return false, err
				})
				if err != nil && lastNamespace != nil {
					err = storageValidationNamespaceDeletionError(lastNamespace, err)
				}
			}
			if err != nil {
				result.CleanupError = err.Error()
				result.Status = "failed"
			}
			return err
		})
	}()
	claim := func(name, storageClass string, restore bool) error {
		modes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		if restore && result.ReadOnly {
			modes = []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany}
		}
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &storageClass, AccessModes: modes, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}}}
		if restore {
			group := "snapshot.storage.k8s.io"
			pvc.Spec.DataSource = &corev1.TypedLocalObjectReference{APIGroup: &group, Kind: "VolumeSnapshot", Name: "probe"}
		}
		_, err := r.clientset.CoreV1().PersistentVolumeClaims(namespace).Create(ctx, pvc, metav1.CreateOptions{})
		return err
	}
	probe := func(name, command string) error {
		no := false
		user := int64(65532)
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}, Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: &no, SecurityContext: &corev1.PodSecurityContext{RunAsUser: &user, RunAsGroup: &user, FSGroup: &user, RunAsNonRoot: func() *bool { value := true; return &value }()}, Containers: []corev1.Container{{Name: "probe", Image: image, TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError, Command: []string{"/comm-agent", "storage-validation-probe", command, "/data"}, SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: func() *bool { value := true; return &value }(), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}, Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("16Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")}}, VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data", ReadOnly: name == "restored"}}}}, Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: name, ReadOnly: name == "restored"}}}}}}
		if name == "restored" && result.Driver == "ebs.csi.eks.amazonaws.com" {
			// The read-only snapshot clone retains the source pod's SELinux labels.
			// An explicit per-run level lets EBS CSI label the mount without rewriting files.
			pod.Spec.SecurityContext.SELinuxOptions = &corev1.SELinuxOptions{Level: storageValidationSELinuxLevel(digest)}
		}
		current, err := r.clientset.CoreV1().Pods(namespace).Create(ctx, pod, metav1.CreateOptions{})
		if err != nil {
			return err
		}
		err = wait.PollUntilContextCancel(ctx, time.Second, true, func(check context.Context) (bool, error) {
			updated, err := r.clientset.CoreV1().Pods(namespace).Get(check, name, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			current = updated
			if current.Status.Phase == corev1.PodFailed {
				return false, storageValidationProbeFailure(current)
			}
			for _, status := range current.Status.ContainerStatuses {
				if status.State.Waiting != nil && (status.State.Waiting.Reason == "ImagePullBackOff" || status.State.Waiting.Reason == "InvalidImageName" || status.State.Waiting.Reason == "CreateContainerConfigError") {
					return false, fmt.Errorf("%s: %s", status.State.Waiting.Reason, status.State.Waiting.Message)
				}
			}
			return current.Status.Phase == corev1.PodSucceeded, nil
		})
		if errors.Is(err, context.DeadlineExceeded) {
			return r.storageValidationProbeTimeout(current, err)
		}
		return err
	}
	if !stage("provision-source", func() error { return claim("source", probeStorageClass, false) }) {
		return
	}
	if !stage("write-test-data", func() error { return probe("source", "write") }) {
		return
	}
	if selection != nil && !stage("verify-test-volume-driver", func() error {
		driver, err := r.boundSnapshotDriver(ctx, namespace, "source", probeStorageClass)
		if err != nil {
			return err
		}
		if driver != result.Driver {
			return fmt.Errorf("test volume uses CSI driver %s, expected %s", driver, result.Driver)
		}
		return nil
	}) {
		return
	}
	if !stage("create-snapshot", func() error {
		resourceClient := r.dynamic.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}).Namespace(namespace)
		_, err := resourceClient.Create(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot", "metadata": map[string]any{"name": "probe", "namespace": namespace, "labels": map[string]any{"hypercdr.io/storage-validation": labels["hypercdr.io/storage-validation"]}}, "spec": map[string]any{"volumeSnapshotClassName": result.SnapshotClass, "source": map[string]any{"persistentVolumeClaimName": "source"}}}}, metav1.CreateOptions{})
		if err != nil {
			return err
		}
		return wait.PollUntilContextCancel(ctx, time.Second, true, func(check context.Context) (bool, error) {
			snapshot, err := resourceClient.Get(check, "probe", metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			message, _, _ := unstructured.NestedString(snapshot.Object, "status", "error", "message")
			if message != "" {
				return false, fmt.Errorf("snapshot: %s", message)
			}
			ready, _, _ := unstructured.NestedBool(snapshot.Object, "status", "readyToUse")
			return ready, nil
		})
	}) {
		return
	}
	if !stage("restore-temporary-volume", func() error { return claim("restored", result.TemporaryStorageClass, true) }) {
		return
	}
	if !stage("verify-restored-data", func() error { return probe("restored", "verify") }) {
		return
	}
	if result.TemporaryFingerprint != "" && !stage("verify-restored-volume-driver", func() error {
		driver, err := r.boundSnapshotDriver(ctx, namespace, "restored", result.TemporaryStorageClass)
		if err != nil {
			return err
		}
		if driver != result.Driver {
			return fmt.Errorf("restored test volume uses CSI driver %s, expected %s", driver, result.Driver)
		}
		return nil
	}) {
		return
	}
	result.Status = "passed"
	return
}

func storageValidationProbeFailure(pod *corev1.Pod) error {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != "probe" || status.State.Terminated == nil {
			continue
		}
		terminated := status.State.Terminated
		summary := fmt.Sprintf("probe container exited with code %d", terminated.ExitCode)
		if terminated.Reason != "" {
			summary += " (" + terminated.Reason + ")"
		}
		if message := strings.TrimSpace(terminated.Message); message != "" {
			summary += ": " + message
		}
		return fmt.Errorf("%s", summary)
	}
	if message := strings.TrimSpace(pod.Status.Reason + " " + pod.Status.Message); message != "" {
		return fmt.Errorf("probe pod failed: %s", message)
	}
	return fmt.Errorf("probe pod failed without a container termination status")
}

func (r *KubernetesClusterReader) storageValidationProbeTimeout(pod *corev1.Pod, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	selector := fields.SelectorFromSet(fields.Set{"involvedObject.uid": string(pod.UID), "type": corev1.EventTypeWarning})
	events, err := r.clientset.CoreV1().Events(pod.Namespace).List(ctx, metav1.ListOptions{FieldSelector: selector.String()})
	var latest *corev1.Event
	if err == nil {
		for index := range events.Items {
			event := &events.Items[index]
			if latest == nil || event.LastTimestamp.After(latest.LastTimestamp.Time) {
				latest = event
			}
		}
	}
	if latest != nil {
		return fmt.Errorf("probe pod %s (%s): %s: %s: %w", pod.Name, pod.Status.Phase, latest.Reason, latest.Message, cause)
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse && condition.Message != "" {
			return fmt.Errorf("probe pod %s (%s): %s: %w", pod.Name, pod.Status.Phase, condition.Message, cause)
		}
	}
	return fmt.Errorf("probe pod %s (%s): %w", pod.Name, pod.Status.Phase, cause)
}

func storageValidationSELinuxLevel(digest [sha256.Size]byte) string {
	first := binary.BigEndian.Uint16(digest[:2]) % 1024
	second := binary.BigEndian.Uint16(digest[2:4]) % 1023
	if second >= first {
		second++
	}
	if first > second {
		first, second = second, first
	}
	return fmt.Sprintf("s0:c%d,c%d", first, second)
}
