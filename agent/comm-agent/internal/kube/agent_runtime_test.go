package kube

import (
	"context"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

func TestVeleroUpgradePullPolicy(t *testing.T) {
	const tagged = "registry.example/velero:v1.19.0-hcdr.21"
	for _, test := range []struct {
		image string
		want  corev1.PullPolicy
	}{
		{tagged, corev1.PullAlways},
		{tagged + "@sha256:bad-digest", corev1.PullAlways},
		{tagged + "@sha256:" + strings.Repeat("a", 64), corev1.PullIfNotPresent},
	} {
		if got := veleroUpgradePullPolicy(test.image); got != test.want {
			t.Errorf("%s pull policy = %s, want %s", test.image, got, test.want)
		}
	}
}

func TestUpgradeOADPUpdatesQualifiedCatalogAndWaitsForReadyRuntime(t *testing.T) {
	catalog := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "operators.coreos.com/v1alpha1", "kind": "CatalogSource", "metadata": map[string]any{"name": "hypercdr-oadp", "namespace": "openshift-marketplace"}, "spec": map[string]any{"image": "registry/old:1"}}}
	subscription := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "operators.coreos.com/v1alpha1", "kind": "Subscription", "metadata": map[string]any{"name": "hypercdr-oadp-operator", "namespace": "openshift-adp"}, "spec": map[string]any{"name": "oadp-operator", "channel": "stable-1.3"}, "status": map[string]any{"installedCSV": "oadp-operator.v1.3.10"}}}
	csv := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "operators.coreos.com/v1alpha1", "kind": "ClusterServiceVersion", "metadata": map[string]any{"name": "oadp-operator.v1.3.10", "namespace": "openshift-adp"}, "status": map[string]any{"phase": "Succeeded"}}}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), catalog, subscription, csv)
	client := fake.NewSimpleClientset(
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "velero", Namespace: "openshift-adp"}, Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "node-agent", Namespace: "openshift-adp"}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 3, UpdatedNumberScheduled: 3, NumberReady: 3}},
	)
	runtimeManager := &KubernetesAgentRuntime{client: client, dynamic: dynamicClient}
	if err := runtimeManager.UpgradeOADP(context.Background(), OADPUpgradeOptions{Namespace: "openshift-adp", CatalogImage: "registry/catalog@sha256:new", Package: "oadp-operator", Channel: "stable-1.3", TargetCSV: "oadp-operator.v1.3.10"}); err != nil {
		t.Fatal(err)
	}
	updated, err := dynamicClient.Resource(schema.GroupVersionResource{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "catalogsources"}).Namespace("openshift-marketplace").Get(context.Background(), "hypercdr-oadp", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	image, _, _ := unstructured.NestedString(updated.Object, "spec", "image")
	if image != "registry/catalog@sha256:new" {
		t.Fatalf("catalog image = %q", image)
	}
}

func TestPreflightRestoreCache(t *testing.T) {
	deletePolicy := corev1.PersistentVolumeReclaimDelete
	client := fake.NewSimpleClientset(
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "cache-sc"}, Provisioner: "csi.example.test", ReclaimPolicy: &deletePolicy},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "node-agent-config", Namespace: "hypercdr-agent"}, Data: map[string]string{"node-agent-config.json": `{"cachePVC":{"storageClass":"cache-sc","residentThresholdInMB":1024}}`}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "backup-repository-config", Namespace: "hypercdr-agent"}, Data: map[string]string{"kopia": `{"cacheLimitMB":4096}`}},
	)
	runtime := &KubernetesAgentRuntime{client: client}
	result, err := runtime.PreflightRestoreCache(context.Background(), "hypercdr-agent")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Enabled || !result.Usable || result.StorageClass != "cache-sc" || result.CacheLimitMB != 4096 {
		t.Fatalf("unexpected preflight result: %+v", result)
	}
}

func TestParseRestoreDataPathFailurePreservesReadOnlyRootCause(t *testing.T) {
	logText := `time="2026-08-27T05:00:14Z" level=error msg="Async fs restore data path failed" error="Failed to run kopia restore: error creating file: open /restore/#innodb_redo/#ib_redo32_tmp: read-only file system"`
	failure, ok := parseRestoreDataPathFailure(logText)
	if !ok {
		t.Fatal("expected restore failure")
	}
	if failure.Code != "RESTORE_VOLUME_FILESYSTEM_READ_ONLY" {
		t.Fatalf("code = %q", failure.Code)
	}
	for _, expected := range []string{"kopia restore", "#ib_redo32_tmp", "read-only file system"} {
		if !strings.Contains(failure.Message, expected) {
			t.Fatalf("message %q does not contain %q", failure.Message, expected)
		}
	}
}

func TestParseRestoreDataPathFailureUsesGenericDataPathCode(t *testing.T) {
	failure, ok := parseRestoreDataPathFailure(`level=error msg="Async fs restore was not completed" error="repository connection reset"`)
	if !ok || failure.Code != "RESTORE_VOLUME_DATA_PATH_FAILED" || !strings.Contains(failure.Message, "connection reset") {
		t.Fatalf("unexpected failure: ok=%v failure=%+v", ok, failure)
	}
}

func TestPreflightRestoreCacheRejectsRetainStorageClass(t *testing.T) {
	retainPolicy := corev1.PersistentVolumeReclaimRetain
	client := fake.NewSimpleClientset(
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "cache-sc"}, Provisioner: "csi.example.test", ReclaimPolicy: &retainPolicy},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "node-agent-config", Namespace: "hypercdr-agent"}, Data: map[string]string{"node-agent-config.json": `{"cachePVC":{"storageClass":"cache-sc","residentThresholdInMB":1024}}`}},
	)
	runtime := &KubernetesAgentRuntime{client: client}
	result, err := runtime.PreflightRestoreCache(context.Background(), "hypercdr-agent")
	if err == nil || result.Usable {
		t.Fatalf("expected unusable Retain cache StorageClass, result=%+v err=%v", result, err)
	}
}

func TestVeleroRuntimeStatusRequiresEveryNodeAgentDigest(t *testing.T) {
	labels := map[string]string{"app": "velero"}
	nodeLabels := map[string]string{"app": "node-agent"}
	client := fake.NewSimpleClientset(
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}, Provisioner: "csi.example.test"},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-agent"}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{"apps"}, Resources: []string{"daemonsets"}, Verbs: []string{"get", "patch", "update"}}, {APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, Verbs: []string{"get", "list", "watch", "create", "patch", "update", "delete"}}}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "velero", Namespace: "hypercdr-agent"}, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "velero", Image: "registry/velero:v1.17.1-hcdr.1"}}}}}, Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "node-agent", Namespace: "hypercdr-agent"}, Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: nodeLabels}}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 2, NumberReady: 2, UpdatedNumberScheduled: 2}},
		readyPod("velero-1", labels, "velero", "registry/velero@sha256:target"),
		readyPod("node-agent-1", nodeLabels, "node-agent", "registry/velero@sha256:target"),
		readyPod("node-agent-2", nodeLabels, "node-agent", "registry/velero@sha256:target"),
	)
	runtime := &KubernetesAgentRuntime{client: client}
	status, err := runtime.VeleroRuntimeStatus(context.Background(), "hypercdr-agent")
	if err != nil {
		t.Fatal(err)
	}
	if status.Version != "v1.17.1-hcdr.1" {
		t.Fatalf("unexpected version %q", status.Version)
	}
	if status.ImageDigest != "sha256:target" || status.NodeAgentImageDigest != "sha256:target" {
		t.Fatalf("unexpected digests: %#v", status)
	}
	if !status.ServerReady || status.NodeAgentReady != 2 || status.NodeAgentDesired != 2 {
		t.Fatalf("unexpected readiness: %#v", status)
	}
}

func TestUpgradeAgentDoesNotAttemptToEscalateItsOwnRBAC(t *testing.T) {
	role := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-agent"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"get", "patch", "update"}}},
	}
	client := fake.NewSimpleClientset(
		role,
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-comm-agent", Namespace: "hypercdr-agent"},
			Spec:       appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "comm-agent", Image: "old"}}}}},
		},
	)
	runtime := &KubernetesAgentRuntime{client: client}
	if err := runtime.UpgradeAgent(context.Background(), AgentUpgradeOptions{Namespace: "hypercdr-agent", Image: "registry/comm-agent:new", Version: "v2"}); err != nil {
		t.Fatal(err)
	}
	deployment, err := client.AppsV1().Deployments("hypercdr-agent").Get(context.Background(), "hypercdr-comm-agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := deployment.Spec.Template.Spec.Containers[0].Image; got != "registry/comm-agent:new" {
		t.Fatalf("comm-agent image = %q", got)
	}
	updatedRole, err := client.RbacV1().ClusterRoles().Get(context.Background(), role.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(updatedRole.Rules) != 1 {
		t.Fatalf("self-upgrade unexpectedly changed RBAC: %#v", updatedRole.Rules)
	}
}

func TestPrepareVeleroUpgradeUsesNamespaceScopedRBAC(t *testing.T) {
	const namespace = "hypercdr-enterprise-agent"
	communityRole := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-agent"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{"apps"}, Resources: []string{"daemonsets"}, Verbs: []string{"get"}}},
	}
	enterpriseRole := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: scopedRBACName("hypercdr-agent", namespace)},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"apps"}, Resources: []string{"daemonsets"}, Verbs: []string{"get", "patch", "update"}},
			{APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, Verbs: []string{"get", "list", "watch", "create", "patch", "update"}},
		},
	}
	client := fake.NewSimpleClientset(communityRole, enterpriseRole)
	runtime := &KubernetesAgentRuntime{client: client}
	if err := runtime.PrepareVeleroUpgrade(context.Background(), namespace); err != nil {
		t.Fatal(err)
	}
	communityAfter, err := client.RbacV1().ClusterRoles().Get(context.Background(), communityRole.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(communityAfter.Rules[0].Verbs) != 1 {
		t.Fatalf("enterprise preparation modified community RBAC: %#v", communityAfter.Rules)
	}
	enterpriseAfter, err := client.RbacV1().ClusterRoles().Get(context.Background(), enterpriseRole.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(enterpriseAfter.Rules, enterpriseRole.Rules) {
		t.Fatalf("enterprise scoped RBAC was unexpectedly modified: %#v", enterpriseAfter.Rules)
	}
}

func TestPrepareVeleroUpgradeRejectsMissingPermissionsWithoutSelfEscalation(t *testing.T) {
	role := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-agent"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"apps"}, Resources: []string{"daemonsets"}, Verbs: []string{"get", "patch", "update"}},
			{APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, Verbs: []string{"get", "list", "watch"}},
		},
	}
	client := fake.NewSimpleClientset(role)
	runtime := &KubernetesAgentRuntime{client: client}
	if err := runtime.PrepareVeleroUpgrade(context.Background(), "hypercdr-agent"); err == nil {
		t.Fatal("expected missing CRD mutation permissions to be rejected")
	}
	updated, err := client.RbacV1().ClusterRoles().Get(context.Background(), role.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updated.Rules, role.Rules) {
		t.Fatalf("permission check attempted self-escalation: %#v", updated.Rules)
	}
}

func TestPrepareVeleroUpgradeDoesNotExpandWildcardReadRule(t *testing.T) {
	role := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-agent"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"get", "list"}},
			{APIGroups: []string{"apps"}, Resources: []string{"daemonsets"}, Verbs: []string{"get", "patch", "update"}},
			{APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, Verbs: []string{"get", "list", "watch", "create", "patch", "update"}},
		},
	}
	client := fake.NewSimpleClientset(role)
	runtime := &KubernetesAgentRuntime{client: client}
	if err := runtime.PrepareVeleroUpgrade(context.Background(), "hypercdr-agent"); err != nil {
		t.Fatal(err)
	}
	updated, err := client.RbacV1().ClusterRoles().Get(context.Background(), role.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.Rules[0].Verbs; len(got) != 2 || got[0] != "get" || got[1] != "list" {
		t.Fatalf("wildcard read rule was expanded: %#v", got)
	}
}

func TestUpgradeVeleroReconcilesProviderPlugins(t *testing.T) {
	labels := map[string]string{"app": "velero"}
	nodeLabels := map[string]string{"app": "node-agent"}
	client := fake.NewSimpleClientset(
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "node-agent-config", Namespace: "hypercdr-agent"}, Data: map[string]string{"extra": "keep", "node-agent-config.json": `{"backupPVC":{"longhorn":{"storageClass":"backup-only"}},"loadAffinity":[],"loadConcurrency":{"globalConfig":1}}`}},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}, Provisioner: "csi.example.test"},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "hypercdr-agent"}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{"apps"}, Resources: []string{"daemonsets"}, Verbs: []string{"get", "patch", "update"}}, {APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, Verbs: []string{"get", "list", "watch", "create", "patch", "update", "delete"}}}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "velero", Namespace: "hypercdr-agent"}, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "velero", Image: "old"}}, InitContainers: []corev1.Container{{Name: "velero-plugin-for-aws", Image: "old-plugin"}}}}}, Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "node-agent", Namespace: "hypercdr-agent"}, Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: nodeLabels}, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "node-agent", Image: "old"}}}}}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 1, UpdatedNumberScheduled: 1, NumberReady: 1}},
	)
	runtime := &KubernetesAgentRuntime{client: client}
	err := runtime.UpgradeVelero(context.Background(), VeleroUpgradeOptions{Namespace: "hypercdr-agent", Image: "registry/velero:new", AWSPluginImage: "registry/aws:new", AzurePluginImage: "registry/azure:new", GCPPluginImage: "registry/gcp:new", ConcurrentBackups: 2, NodeAgentConcurrency: 2, PrepareQueueLength: 4, CacheStorageClass: "fast", CacheResidentThresholdMB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := client.AppsV1().Deployments("hypercdr-agent").Get(context.Background(), "velero", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	images := map[string]string{}
	for _, container := range deployment.Spec.Template.Spec.InitContainers {
		images[container.Name] = container.Image
	}
	for name, expected := range map[string]string{"velero-plugin-for-aws": "registry/aws:new", "velero-plugin-for-microsoft-azure": "registry/azure:new", "velero-plugin-for-gcp": "registry/gcp:new"} {
		if images[name] != expected {
			t.Fatalf("plugin %s image = %q, want %q", name, images[name], expected)
		}
	}
	if deployment.Spec.Template.Spec.Containers[0].ImagePullPolicy != corev1.PullAlways {
		t.Fatalf("velero image pull policy = %q, want Always", deployment.Spec.Template.Spec.Containers[0].ImagePullPolicy)
	}
	if deployment.Spec.Template.Annotations["hypercdr.io/storage-on-demand-image"] != deployment.Spec.Template.Spec.Containers[0].Image || deployment.Spec.Template.Annotations["hypercdr.io/storage-on-demand-supported"] != "" {
		t.Fatal("upgrade must bind capability metadata to the new image without inheriting unsupported capabilities")
	}
	for _, container := range deployment.Spec.Template.Spec.InitContainers {
		if container.ImagePullPolicy != corev1.PullAlways {
			t.Fatalf("plugin %s image pull policy = %q, want Always", container.Name, container.ImagePullPolicy)
		}
	}
	if got := deployment.Spec.Template.Spec.Containers[0].Args; !containsString(got, "--concurrent-backups=2") {
		t.Fatalf("velero args missing concurrent backup setting: %v", got)
	}
	if got := deployment.Spec.Template.Spec.Containers[0].Args; !containsString(got, "--features=EnableCSI") {
		t.Fatalf("velero args missing CSI support: %v", got)
	}
	daemonSet, err := client.AppsV1().DaemonSets("hypercdr-agent").Get(context.Background(), "node-agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := daemonSet.Spec.Template.Spec.Containers[0].Args; !containsString(got, "--node-agent-configmap=node-agent-config") {
		t.Fatalf("node-agent args missing config map setting: %v", got)
	}
	if got := daemonSet.Spec.Template.Spec.Containers[0].Args; !containsString(got, "--backup-repository-configmap=backup-repository-config") {
		t.Fatalf("node-agent args missing repository config map setting: %v", got)
	}
	if daemonSet.Spec.Template.Spec.Containers[0].ImagePullPolicy != corev1.PullAlways {
		t.Fatalf("node-agent image pull policy = %q, want Always", daemonSet.Spec.Template.Spec.Containers[0].ImagePullPolicy)
	}
	configMap, err := client.CoreV1().ConfigMaps("hypercdr-agent").Get(context.Background(), "node-agent-config", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(configMap.Data["node-agent-config.json"], `"storageClass":"fast"`) {
		t.Fatalf("unexpected node-agent config: %v", configMap.Data)
	}
	if configMap.Data["extra"] != "keep" || !strings.Contains(configMap.Data["node-agent-config.json"], `"backupPVC":{"longhorn":{"storageClass":"backup-only"}}`) || !strings.Contains(configMap.Data["node-agent-config.json"], `"globalConfig":2`) {
		t.Fatalf("upgrade discarded snapshot temporary-volume configuration or failed to update managed settings: %v", configMap.Data)
	}
	repositoryConfig, err := client.CoreV1().ConfigMaps("hypercdr-agent").Get(context.Background(), "backup-repository-config", metav1.GetOptions{})
	if err != nil || !strings.Contains(repositoryConfig.Data["kopia"], `"cacheLimitMB":5120`) {
		t.Fatalf("unexpected repository config: %v, err=%v", repositoryConfig, err)
	}
	role, err := client.RbacV1().ClusterRoles().Get(context.Background(), "hypercdr-agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"create", "update", "patch"} {
		if !containsString(role.Rules[1].Verbs, verb) {
			t.Fatalf("CRD rule missing %q after upgrade preparation: %v", verb, role.Rules[1].Verbs)
		}
	}
}

func readyPod(name string, labels map[string]string, container string, imageID string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "hypercdr-agent", Labels: labels}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: container, Ready: true, ImageID: imageID}}}}
}
