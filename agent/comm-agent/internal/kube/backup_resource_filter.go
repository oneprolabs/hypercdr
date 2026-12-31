package kube

import (
	"context"
	"fmt"
	"slices"

	"hypercdr-platform/agent/comm-agent/pkg/protocol"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ResolveBackupResourceFilters returns exact resource names grouped by
// namespace and API resource for the requested selection.
func (a *DynamicManifestApplier) ResolveBackupResourceFilters(ctx context.Context, namespaces []string, selection protocol.ResourceSelection) (map[string]map[string][]string, error) {
	if a.discovery == nil {
		return nil, fmt.Errorf("backup resource discovery is unavailable")
	}
	reader := &KubernetesClusterReader{discovery: a.discovery}
	resources := restorablePreferredResources(reader.readAPIResources())
	if len(resources) == 0 {
		return nil, fmt.Errorf("backup resource discovery returned no resource types")
	}
	result := make(map[string]map[string][]string, len(namespaces))
	for _, namespace := range namespaces {
		selected := make(map[string][]string)
		result[namespace] = selected
		for _, resource := range resources {
			if !resource.Namespaced {
				continue
			}
			gvr := schema.GroupVersionResource{Group: resource.Group, Version: resource.Version, Resource: resource.Resource}
			objects, err := a.client.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, fmt.Errorf("resolve backup filter for %s in %s: %w", gvr.GroupResource(), namespace, err)
			}
			key := gvr.GroupResource().String()
			for _, item := range objects.Items {
				if protocol.MatchesResourceFilters(selection, resource.Kind, item.GetName(), item.GetLabels()) {
					selected[key] = append(selected[key], item.GetName())
				}
			}
			slices.Sort(selected[key])
		}
	}
	return result, nil
}
