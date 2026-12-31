package httpserver

import (
	"testing"

	"hypercdr-platform/platform/backend/internal/store"
)

func TestBackupDispatchPreservesDependencySelection(t *testing.T) {
	unselected := false
	selection := protocolResourceSelection(store.ResourceSelection{
		IncludeRules: []store.ResourceFilterRule{{
			Mode: "object", Resource: "Deployment", Names: []string{"mysql"},
			Dependencies: []store.ResourceDependency{
				{Kind: "ConfigMap", Name: "init"},
				{Kind: "PersistentVolumeClaim", Name: "data", Selected: &unselected},
			},
		}},
	})
	deps := selection.IncludeRules[0].Dependencies
	if len(deps) != 2 || deps[0].Name != "init" || deps[0].Selected != nil ||
		deps[1].Name != "data" || deps[1].Selected == nil || *deps[1].Selected {
		t.Fatalf("unexpected dispatched dependencies: %+v", deps)
	}
}
