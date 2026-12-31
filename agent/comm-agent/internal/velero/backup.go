package velero

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

type BackupManifest struct {
	ResourceSelection       protocol.ResourceSelection               `json:"-"`
	SnapshotStorage         *[]protocol.SnapshotStorageConfiguration `json:"-"`
	SnapshotPVCs            bool                                     `json:"-"`
	SnapshotPVCNames        []string                                 `json:"-"`
	SnapshotPVCExcludeNames []string                                 `json:"-"`
	ResourcePolicyYAML      string                                   `json:"-"`
	APIVersion              string                                   `json:"apiVersion"`
	Kind                    string                                   `json:"kind"`
	Metadata                ManifestMetadata                         `json:"metadata"`
	Spec                    BackupManifestSpec                       `json:"spec"`
}

type ManifestMetadata struct {
	Annotations map[string]string `json:"annotations,omitempty"`
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// BackupManifestSpec mirrors the Velero v1 Backup CR. The wire shape is
// intentionally close to upstream so future fields can be added without
// protocol changes on the platform side.
type BackupManifestSpec struct {
	ResourcePolicy                   *ResourcePolicyReference `json:"resourcePolicy,omitempty"`
	Metadata                         *BackupTemplateMetadata  `json:"metadata,omitempty"`
	IncludedNamespaces               []string                 `json:"includedNamespaces"`
	IncludedResources                []string                 `json:"includedResources,omitempty"`
	ExcludedNamespaces               []string                 `json:"excludedNamespaces,omitempty"`
	ExcludedResources                []string                 `json:"excludedResources,omitempty"`
	IncludedClusterScopedResources   []string                 `json:"includedClusterScopedResources,omitempty"`
	IncludedNamespaceScopedResources []string                 `json:"includedNamespaceScopedResources,omitempty"`
	ExcludedClusterScopedResources   []string                 `json:"excludedClusterScopedResources,omitempty"`
	ExcludedNamespaceScopedResources []string                 `json:"excludedNamespaceScopedResources,omitempty"`
	LabelSelector                    *protocol.LabelSelector  `json:"labelSelector,omitempty"`
	StorageLocation                  string                   `json:"storageLocation,omitempty"`
	IncludeClusterResources          *bool                    `json:"includeClusterResources,omitempty"`
	SnapshotVolumes                  *bool                    `json:"snapshotVolumes,omitempty"`
	DefaultVolumesToFsBackup         *bool                    `json:"defaultVolumesToFsBackup,omitempty"`
	SnapshotMoveData                 *bool                    `json:"snapshotMoveData,omitempty"`
}

type BackupTemplateMetadata struct {
	Labels map[string]string `json:"labels,omitempty"`
}

type BackupBuildInput struct {
	TaskID          string
	CommandID       string
	SourceClusterID string
	AgentNamespace  string
	Command         protocol.BackupCommand
}

func BuildBackupManifest(input BackupBuildInput) (BackupManifest, error) {
	if input.Command.ConsistencyGroup != nil {
		return BackupManifest{}, fmt.Errorf("explicit consistency groups require coordinated capture; refusing ordinary backup")
	}
	sourceNamespaces := input.Command.SourceNamespaces
	if len(sourceNamespaces) == 0 && input.Command.SourceNamespace != "" {
		sourceNamespaces = []string{input.Command.SourceNamespace}
	}
	if len(sourceNamespaces) == 0 {
		return BackupManifest{}, fmt.Errorf("backup source namespace is required")
	}
	sourceNamespace := sourceNamespaces[0]
	agentNamespace := input.AgentNamespace
	if agentNamespace == "" {
		agentNamespace = "hypercdr-agent"
	}
	for _, namespace := range sourceNamespaces {
		if namespace == agentNamespace {
			return BackupManifest{}, fmt.Errorf("refusing to back up agent namespace %q", namespace)
		}
	}
	name := input.Command.VeleroBackupName
	if name == "" {
		name = backupName(sourceNamespace, input.TaskID)
	}
	trigger := input.Command.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	manifest := BackupManifest{
		ResourceSelection:       input.Command.ResourceSelection,
		SnapshotStorage:         input.Command.SnapshotStorage,
		SnapshotPVCs:            protocol.IncludesSnapshotPVCs(input.Command.ResourceSelection, input.Command.IncludedResources, input.Command.ExcludedResources),
		SnapshotPVCNames:        selectedPVCNames(input.Command.ResourceSelection),
		SnapshotPVCExcludeNames: excludedPVCNames(input.Command.ResourceSelection),
		APIVersion:              "velero.io/v1",
		Kind:                    "Backup",
		Metadata: ManifestMetadata{
			Name:      name,
			Namespace: agentNamespace,
			Labels: map[string]string{
				"hypercdr.io/task-id":          input.TaskID,
				"hypercdr.io/command-id":       input.CommandID,
				"hypercdr.io/managed-by":       "hypercdr",
				"hypercdr.io/source-namespace": sourceNamespace,
				"hypercdr.io/backup-mode":      trigger,
			},
		},
		Spec: BackupManifestSpec{
			IncludedNamespaces:       sourceNamespaces,
			IncludedResources:        input.Command.IncludedResources,
			StorageLocation:          input.Command.StorageRepo,
			IncludeClusterResources:  boolPtr(input.Command.IncludeClusterResources),
			SnapshotVolumes:          boolPtr(false),
			DefaultVolumesToFsBackup: boolPtr(true),
			ExcludedResources:        input.Command.ExcludedResources,
		},
	}
	manifest.ResourcePolicyYAML = buildObjectResourcePolicyYAML(sourceNamespaces, input.Command.ResourceSelection)
	if err := validateResourceSelection(input.Command.ResourceSelection); err != nil {
		return BackupManifest{}, err
	}
	// Velero v1.18's scoped resource fields must never be mixed with the
	// legacy generic fields. Only custom selections use them; the all mode
	// intentionally leaves every filter absent to preserve native defaults.
	if err := configureDataProtection(&manifest.Spec, input.Command.DataProtectionMode); err != nil {
		return BackupManifest{}, err
	}
	if input.Command.ResourceSelection.Mode == "exclude" {
		manifest.Spec.IncludedResources = nil
		manifest.Spec.ExcludedResources = nil
		manifest.Spec.IncludedNamespaceScopedResources = []string{"*"}
		manifest.Spec.ExcludedNamespaceScopedResources = expandScopedResourceExclusions(input.Command.ResourceSelection.NamespaceScoped)
		manifest.Spec.ExcludedClusterScopedResources = []string{"*"}
		manifest.Spec.IncludeClusterResources = nil
	} else if input.Command.ResourceSelection.Mode == "custom" {
		// "custom" is the existing include-list protocol mode, also used by
		// the Selected types only editor. No selected cluster types means
		// application-only scope, including for plugin-added dependencies.
		manifest.Spec.IncludedResources = nil
		manifest.Spec.ExcludedResources = nil
		manifest.Spec.IncludedNamespaceScopedResources = input.Command.ResourceSelection.NamespaceScoped
		manifest.Spec.IncludedClusterScopedResources = input.Command.ResourceSelection.ClusterScoped
		if len(input.Command.ResourceSelection.ClusterScoped) == 0 {
			manifest.Spec.ExcludedClusterScopedResources = []string{"*"}
		}
		manifest.Spec.IncludeClusterResources = nil
	}
	if len(input.Command.LabelSelector.MatchLabels) > 0 || len(input.Command.LabelSelector.MatchExpressions) > 0 {
		selector := input.Command.LabelSelector
		manifest.Spec.LabelSelector = &selector
	}
	if input.Command.PlanID != "" {
		manifest.Metadata.Labels["hypercdr.io/plan-id"] = input.Command.PlanID
	}
	if input.SourceClusterID != "" {
		manifest.Metadata.Labels["hypercdr.io/source-cluster-id"] = input.SourceClusterID
	}
	return manifest, nil
}

func validateResourceSelection(selection protocol.ResourceSelection) error {
	return nil
}

func selectedPVCNames(selection protocol.ResourceSelection) []string {
	if len(selection.IncludeRules) == 0 {
		return nil
	}
	names := []string{}
	for _, rule := range selection.IncludeRules {
		if strings.EqualFold(rule.Resource, "PersistentVolumeClaim") {
			names = append(names, rule.Names...)
		}
		for _, dependency := range rule.Dependencies {
			if strings.EqualFold(dependency.Kind, "PersistentVolumeClaim") && (dependency.Selected == nil || *dependency.Selected) {
				names = append(names, dependency.Name)
			}
		}
	}
	return names
}

func excludedPVCNames(selection protocol.ResourceSelection) []string {
	var names []string
	for _, rule := range selection.ExcludeRules {
		if strings.EqualFold(rule.Resource, "PersistentVolumeClaim") {
			names = append(names, rule.Names...)
		}
	}
	return names
}

// expandScopedResourceExclusions keeps exclusions complete when Kubernetes
// exposes one logical resource through multiple API groups. Events are served
// through both core/v1 (events) and events.k8s.io/v1
// (events.events.k8s.io); excluding only one still lets Velero back up the
// other representation.
func expandScopedResourceExclusions(resources []string) []string {
	seen := make(map[string]struct{}, len(resources)+1)
	out := make([]string, 0, len(resources)+1)
	add := func(resource string) {
		resource = strings.TrimSpace(resource)
		if resource == "" {
			return
		}
		if _, exists := seen[resource]; exists {
			return
		}
		seen[resource] = struct{}{}
		out = append(out, resource)
	}
	for _, resource := range resources {
		add(resource)
		if resource == "events" {
			add("events.events.k8s.io")
		} else if resource == "events.events.k8s.io" {
			add("events")
		}
	}
	return out
}

// convertExcludeRules turns protocol-level ExcludeRule entries into the
// "<group>/<resource>" form that the Velero Backup CR expects in
// spec.excludedResources. Group "core" is normalised to the empty string
// (Velero convention). Empty resources are skipped. The output preserves
// the input order and removes duplicates. If no rules survive
// normalisation, a nil slice is returned so the JSON marshaler omits the
// field entirely.
func convertExcludeRules(rules []protocol.ExcludeRule) []string {
	if len(rules) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		group := strings.TrimSpace(r.Group)
		if group == "core" {
			group = ""
		}
		for _, resourceItem := range strings.Split(r.Resource, ",") {
			resource := strings.TrimSpace(resourceItem)
			if resource == "" {
				continue
			}
			var key string
			if group == "" {
				key = resource
			} else {
				key = group + "/" + resource
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, key)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func boolPtr(value bool) *bool {
	return &value
}

func backupName(namespace string, taskID string) string {
	taskPart := sanitizeTaskID(taskID)
	base := "hcdr-" + sanitizeName(namespace) + "-" + time.Now().UTC().Format("20060102150405") + "-" + taskPart
	if len(base) > 63 {
		return base[:63]
	}
	return base
}

func sanitizeTaskID(taskID string) string {
	taskPart := strings.ReplaceAll(taskID, "-", "")
	if len(taskPart) > 8 {
		taskPart = taskPart[:8]
	}
	if taskPart == "" {
		return "task"
	}
	return taskPart
}

func sanitizeName(value string) string {
	value = strings.ToLower(value)
	re := regexp.MustCompile(`[^a-z0-9-]+`)
	value = re.ReplaceAllString(value, "-")
	value = strings.Trim(value, "-")
	if value == "" {
		return "backup"
	}
	return value
}

func buildObjectResourcePolicyYAML(namespaces []string, selection protocol.ResourceSelection) string {
	if len(selection.IncludeRules) == 0 && len(selection.ExcludeRules) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("version: v1\nnamespacedFilterPolicies:\n")
	for _, namespace := range namespaces {
		b.WriteString("- namespaces: [")
		b.WriteString(namespace)
		b.WriteString("]\n  resourceFilters:\n")
		// A policy containing only exclusions must retain the default namespace
		// scope. Without this catch-all, Velero treats the listed kinds as an
		// allowlist and silently drops unrelated PVCs and workloads.
		if len(selection.IncludeRules) == 0 && len(selection.ExcludeRules) > 0 {
			b.WriteString("    - kinds: [\"*\"]\n")
		}
		included := map[string][]string{}
		excluded := map[string][]string{}
		for _, rule := range selection.IncludeRules {
			if rule.Mode == "label" {
				writeResourceFilterYAML(&b, rule, false)
				continue
			}
			if rule.Resource != "" && len(rule.Names) > 0 {
				included[rule.Resource] = append(included[rule.Resource], rule.Names...)
			}
			for _, dependency := range rule.Dependencies {
				if dependency.Selected == nil || *dependency.Selected {
					included[dependency.Kind] = append(included[dependency.Kind], dependency.Name)
				}
			}
		}
		for _, rule := range selection.ExcludeRules {
			if rule.Mode == "label" {
				writeResourceFilterYAML(&b, rule, true)
				continue
			}
			if len(selection.IncludeRules) == 0 || len(included[rule.Resource]) > 0 {
				excluded[rule.Resource] = append(excluded[rule.Resource], rule.Names...)
			}
		}
		kinds := make([]string, 0, len(included)+len(excluded))
		for kind := range included {
			kinds = append(kinds, kind)
		}
		for kind, names := range excluded {
			if len(included[kind]) == 0 && kind != "" && len(names) > 0 {
				kinds = append(kinds, kind)
			}
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			fmt.Fprintf(&b, "    - kinds: [%s]\n", kind)
			if names := included[kind]; len(names) > 0 {
				fmt.Fprintf(&b, "      names: [%s]\n", strings.Join(names, ", "))
			}
			if names := excluded[kind]; len(names) > 0 {
				fmt.Fprintf(&b, "      excludedNames: [%s]\n", strings.Join(names, ", "))
			}
		}
	}
	return b.String()
}

func writeResourceFilterYAML(b *strings.Builder, rule protocol.ResourceFilterRule, excluded bool) {
	if rule.Mode == "label" {
		parts := strings.SplitN(strings.TrimSpace(rule.Label), "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
			return
		}
		if excluded {
			b.WriteString("    - kinds: [\"*\"]\n      labelSelector:\n        matchExpressions:\n        - key: ")
			b.WriteString(strings.TrimSpace(parts[0]))
			b.WriteString("\n          operator: NotIn\n          values: [")
			b.WriteString(strings.TrimSpace(parts[1]))
			b.WriteString("]\n")
		} else {
			b.WriteString("    - kinds: [\"*\"]\n      labelSelector:\n        matchLabels:\n          ")
			b.WriteString(strings.TrimSpace(parts[0]))
			b.WriteString(": ")
			b.WriteString(strings.TrimSpace(parts[1]))
			b.WriteByte('\n')
		}
		return
	}
}

// ResourcePolicyReference selects a native Velero volume policy ConfigMap.
type ResourcePolicyReference struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// ApplyResolvedResourceFilters records the exact objects selected by the
// label and object rules for this backup attempt.
func (manifest *BackupManifest) ApplyResolvedResourceFilters(resolved map[string]map[string][]string) error {
	var policy strings.Builder
	policy.WriteString("version: v1\nnamespacedFilterPolicies:\n")
	pvcs := make([]string, 0)
	for _, namespace := range manifest.Spec.IncludedNamespaces {
		resources := resolved[namespace]
		if len(resources) == 0 {
			return fmt.Errorf("backup filters selected no objects in namespace %s", namespace)
		}
		fmt.Fprintf(&policy, "- namespaces: [%s]\n  resourceFilters:\n", strconv.Quote(namespace))
		kinds := make([]string, 0, len(resources))
		for kind := range resources {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			names := make([]string, 0, len(resources[kind]))
			for _, name := range resources[kind] {
				names = append(names, strconv.Quote(name))
			}
			fmt.Fprintf(&policy, "    - kinds: [%s]\n      names: [%s]\n", strconv.Quote(kind), strings.Join(names, ", "))
		}
		pvcs = append(pvcs, resources["persistentvolumeclaims"]...)
	}
	manifest.ResourcePolicyYAML = policy.String()
	manifest.SnapshotPVCNames = pvcs
	manifest.SnapshotPVCExcludeNames = nil
	return nil
}
