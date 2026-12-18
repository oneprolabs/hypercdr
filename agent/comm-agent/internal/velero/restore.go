package velero

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"

	"hypercdr-platform/agent/comm-agent/internal/consistency"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

type RestoreManifest struct {
	RecordNamespaceOwnership func(protocol.RecoveryNamespaceOwnership) error `json:"-"`
	APIVersion               string                                          `json:"apiVersion"`
	Kind                     string                                          `json:"kind"`
	Metadata                 ManifestMetadata                                `json:"metadata"`
	Spec                     RestoreManifestSpec                             `json:"spec"`
	StorageClassMappings     map[string]string                               `json:"-"`
	ImageMappings            map[string]string                               `json:"-"`
	ConsistencyRules         string                                          `json:"-"`
	ConsistencyEvidence      *protocol.ConsistencyRestoreEvidence            `json:"-"`
}

type RestoreManifestSpec struct {
	BackupName              string                     `json:"backupName"`
	IncludedNamespaces      []string                   `json:"includedNamespaces,omitempty"`
	NamespaceMapping        map[string]string          `json:"namespaceMapping,omitempty"`
	IncludeClusterResources bool                       `json:"includeClusterResources"`
	ExistingResourcePolicy  string                     `json:"existingResourcePolicy,omitempty"`
	PreserveNodePorts       *bool                      `json:"preserveNodePorts,omitempty"`
	ResourceModifier        *TypedLocalObjectReference `json:"resourceModifier,omitempty"`
	IncludedResources       []string                   `json:"includedResources,omitempty"`
	ExcludedResources       []string                   `json:"excludedResources,omitempty"`
}

type RestoreBuildInput struct {
	TaskID         string
	CommandID      string
	TaskType       string
	AgentNamespace string
	Command        protocol.RestoreCommand
	Consistency    *consistency.Record
}

type TypedLocalObjectReference struct {
	APIGroup *string `json:"apiGroup,omitempty"`
	Kind     string  `json:"kind"`
	Name     string  `json:"name"`
}

type ResourceModifierConfigMap struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   ManifestMetadata  `json:"metadata"`
	Data       map[string]string `json:"data"`
}

func BuildRestoreManifest(input RestoreBuildInput) (RestoreManifest, error) {
	if err := protocol.ValidateConsistencyRestoreEvidence(input.Command); err != nil {
		return RestoreManifest{}, err
	}
	if input.Command.ConsistencyEvidence != nil {
		if input.Consistency != nil {
			return RestoreManifest{}, fmt.Errorf("restore consistency evidence has multiple sources")
		}
		record := input.Command.ConsistencyEvidence.Record
		input.Consistency = &record
	}
	if input.Command.VeleroBackupName == "" {
		return RestoreManifest{}, fmt.Errorf("restore velero backup name is required")
	}
	sourceNamespaces := input.Command.SourceNamespaces
	if len(sourceNamespaces) == 0 && input.Command.SourceNamespace != "" {
		sourceNamespaces = []string{input.Command.SourceNamespace}
	}
	if len(sourceNamespaces) == 0 {
		return RestoreManifest{}, fmt.Errorf("restore source namespace is required")
	}
	sourceNamespace := sourceNamespaces[0]
	agentNamespace := input.AgentNamespace
	if agentNamespace == "" {
		agentNamespace = "hypercdr-agent"
	}
	restoreTaskID := input.TaskID
	if input.Command.ConsistencyEvidence != nil {
		restoreTaskID = fmt.Sprintf("%x", sha256.Sum256([]byte(input.TaskID)))
	}

	manifest := RestoreManifest{
		APIVersion: "velero.io/v1",
		Kind:       "Restore",
		Metadata: ManifestMetadata{
			Name:      restoreName(sourceNamespace, restoreTaskID),
			Namespace: agentNamespace,
			Labels: map[string]string{
				"hypercdr.io/task-id":          input.TaskID,
				"hypercdr.io/command-id":       input.CommandID,
				"hypercdr.io/task-type":        input.TaskType,
				"hypercdr.io/restore-mode":     input.Command.RestoreMode,
				"hypercdr.io/conflict-policy":  input.Command.ConflictPolicy,
				"hypercdr.io/source-namespace": sourceNamespace,
				"hypercdr.io/target-namespace": input.Command.TargetNamespace,
			},
		},
		Spec: RestoreManifestSpec{
			BackupName:              input.Command.VeleroBackupName,
			IncludedNamespaces:      sourceNamespaces,
			IncludeClusterResources: input.Command.IncludeClusterScoped,
			ExistingResourcePolicy:  existingResourcePolicy(input.Command.ConflictPolicy),
			PreserveNodePorts:       boolPtr(shouldPreserveNodePorts(input.Command)),
			IncludedResources:       input.Command.IncludedResources,
			ExcludedResources:       input.Command.ExcludedResources,
		},
		StorageClassMappings: input.Command.StorageClassMappings,
		ImageMappings:        input.Command.ImageMappings,
	}
	if input.TaskType == "drill" {
		mappings, err := json.Marshal(input.Command.StorageClassMappings)
		if err != nil {
			return RestoreManifest{}, fmt.Errorf("encode deferred restore storage mappings: %w", err)
		}
		manifest.Metadata.Annotations = map[string]string{
			"hypercdr.io/deferred-restore-claims":  "true",
			"hypercdr.io/restore-storage-mappings": string(mappings),
		}
	}

	manifest.Spec.ResourceModifier = &TypedLocalObjectReference{
		APIGroup: stringPtr(""),
		Kind:     "configmap",
		Name:     resourceModifierName(manifest.Metadata.Name),
	}
	if len(input.Command.TargetNamespaces) > 0 {
		manifest.Spec.NamespaceMapping = input.Command.TargetNamespaces
	} else if input.Command.TargetNamespace != "" && input.Command.TargetNamespace != sourceNamespace {
		manifest.Spec.NamespaceMapping = map[string]string{sourceNamespace: input.Command.TargetNamespace}
	}
	if input.Consistency != nil {
		rules, err := BuildConsistencyRestoreRules(*input.Consistency, sourceNamespaces)
		if err != nil {
			return RestoreManifest{}, err
		}
		manifest.ConsistencyRules = rules
		manifest.ConsistencyEvidence = input.Command.ConsistencyEvidence
	}
	return manifest, nil
}

func BuildRestoreResourceModifierConfigMap(manifest RestoreManifest) ResourceModifierConfigMap {
	namespaces := manifest.Spec.IncludedNamespaces
	if len(namespaces) == 0 {
		namespaces = []string{"*"}
	}
	preserveNodePorts := manifest.Spec.PreserveNodePorts != nil && *manifest.Spec.PreserveNodePorts
	resetPodNetwork := false
	for source, target := range manifest.Spec.NamespaceMapping {
		if source != "" && target != "" && source != target {
			resetPodNetwork = true
			break
		}
	}
	return ResourceModifierConfigMap{
		APIVersion: "v1",
		Kind:       "ConfigMap",
		Metadata: ManifestMetadata{
			Name:      resourceModifierName(manifest.Metadata.Name),
			Namespace: manifest.Metadata.Namespace,
			Labels:    manifest.Metadata.Labels,
		},
		Data: map[string]string{
			"resource-modifiers.yaml": restoreResourceModifierYAML(namespaces, preserveNodePorts, resetPodNetwork, manifest.StorageClassMappings, manifest.ImageMappings) + manifest.ConsistencyRules,
		},
	}
}

func restoreName(namespace string, taskID string) string {
	taskPart := sanitizeTaskID(taskID)
	base := "hcdr-restore-" + sanitizeName(namespace) + "-" + taskPart
	if len(base) > 63 {
		return base[:63]
	}
	return base
}

func resourceModifierName(restoreName string) string {
	const suffix = "-restore-mod"
	if len(restoreName)+len(suffix) <= 63 {
		return restoreName + suffix
	}
	return restoreName[:63-len(suffix)] + suffix
}

func restoreResourceModifierYAML(namespaces []string, preserveNodePorts bool, resetPodNetwork bool, storageMappings map[string]string, imageMappings map[string]string) string {
	yaml := "version: v1\nresourceModifierRules:\n- conditions:\n    groupResource: persistentvolumeclaims\n    namespaces:\n"
	for _, namespace := range namespaces {
		yaml += "    - " + namespace + "\n"
	}
	yaml += "  mergePatches:\n  - patchData: |\n      {\"spec\":{\"volumeName\":null}}\n"
	if resetPodNetwork {
		// Namespace-clone restores on OpenShift must not reuse the source Pod's
		// OVN/CNI allocation. These runtime annotations are present in Velero's Pod
		// object and, when restored unchanged into another namespace on the same
		// cluster, cause the source and Drill Pods to receive identical IP and MAC
		// addresses. A merge patch is intentionally used so Pods without either
		// annotation remain valid. In-place recovery keeps the annotations because
		// updating a live source Pod's network identity would be unsafe.
		yaml += "- conditions:\n    groupResource: pods\n    namespaces:\n"
		for _, namespace := range namespaces {
			yaml += "    - " + namespace + "\n"
		}
		yaml += "  mergePatches:\n  - patchData: |\n      {\"metadata\":{\"annotations\":{\"k8s.ovn.org/pod-networks\":null,\"k8s.v1.cni.cncf.io/network-status\":null}}}\n"
	}
	if !preserveNodePorts {
		yaml += "- conditions:\n    groupResource: services\n    namespaces:\n"
		for _, namespace := range namespaces {
			yaml += "    - " + namespace + "\n"
		}
		yaml += "    matches:\n    - path: \"/spec/type\"\n      value: \"NodePort\"\n"
		yaml += "  patches:\n  - operation: remove\n    path: \"/spec/ports/0/nodePort\"\n"
	}
	for _, source := range sortedMappingKeys(storageMappings) {
		yaml += "- conditions:\n    groupResource: persistentvolumeclaims\n    namespaces:\n"
		for _, namespace := range namespaces {
			yaml += "    - " + namespace + "\n"
		}
		yaml += "    matches:\n    - path: /spec/storageClassName\n      value: " + yamlString(source) + "\n"
		yaml += "  patches:\n  - operation: replace\n    path: /spec/storageClassName\n    value: " + yamlString(storageMappings[source]) + "\n"
	}
	for _, source := range sortedMappingKeys(imageMappings) {
		// Map only the concrete restored Pod at this stage. Mutating a workload
		// PodTemplate changes its controller hash and can delete the Pod UID used
		// by PodVolumeRestore. Controller templates are updated after restoration.
		for _, resource := range []struct{ group, path string }{{"pods", "/spec"}} {
			for _, containers := range []string{"containers", "initContainers"} {
				for index := 0; index < 10; index++ {
					path := fmt.Sprintf("%s/%s/%d/image", resource.path, containers, index)
					yaml += "- conditions:\n    groupResource: " + resource.group + "\n    namespaces:\n"
					for _, namespace := range namespaces {
						yaml += "    - " + namespace + "\n"
					}
					yaml += "    matches:\n    - path: " + path + "\n      value: " + yamlString(source) + "\n"
					yaml += "  patches:\n  - operation: replace\n    path: " + path + "\n    value: " + yamlString(imageMappings[source]) + "\n"
				}
			}
		}
	}
	return yaml
}

func sortedMappingKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if key != "" && value != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func yamlString(value string) string { encoded, _ := json.Marshal(value); return string(encoded) }

func shouldPreserveNodePorts(command protocol.RestoreCommand) bool {
	return command.ConflictPolicy == "replace" && command.TargetNamespace == command.SourceNamespace
}

func existingResourcePolicy(conflictPolicy string) string {
	switch conflictPolicy {
	case "update", "overwrite", "replace":
		return "update"
	default:
		return "none"
	}
}

func stringPtr(value string) *string {
	return &value
}
