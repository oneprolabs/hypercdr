package protocol

import "testing"

func TestMatchesMixedResourceFilters(t *testing.T) {
	unchecked := false
	object := ResourceFilterRule{
		Mode: "object", Resource: "Deployment", Names: []string{"mysql"},
	}
	label := ResourceFilterRule{Mode: "label", Label: "app=mysql;tier=db"}
	for _, tc := range []struct {
		name             string
		include, exclude []ResourceFilterRule
		kind, object     string
		labels           map[string]string
		want             bool
	}{
		{"object excluded by label", []ResourceFilterRule{object}, []ResourceFilterRule{label}, "Deployment", "mysql", map[string]string{"app": "mysql", "tier": "db"}, false},
		{"partial label does not exclude", []ResourceFilterRule{object}, []ResourceFilterRule{label}, "Deployment", "mysql", map[string]string{"app": "mysql"}, true},
		{"label excluded by object", []ResourceFilterRule{label}, []ResourceFilterRule{object}, "Deployment", "mysql", map[string]string{"app": "mysql", "tier": "db"}, false},
		{"mixed includes form union", []ResourceFilterRule{object, label}, nil, "ConfigMap", "init", map[string]string{"app": "mysql", "tier": "db"}, true},
		{"unmatched object remains with exclude only", nil, []ResourceFilterRule{label}, "ConfigMap", "other", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := ResourceSelection{IncludeRules: tc.include, ExcludeRules: tc.exclude}
			if got := MatchesResourceFilters(selection, tc.kind, tc.object, tc.labels); got != tc.want {
				t.Fatalf("match = %v, want %v", got, tc.want)
			}
		})
	}
	object.Dependencies = []ResourceDependency{
		{Kind: "PersistentVolumeClaim", Name: "data"},
		{Kind: "PersistentVolumeClaim", Name: "cache", Selected: &unchecked},
	}
	selection := ResourceSelection{IncludeRules: []ResourceFilterRule{object, label}}
	if !MatchesResourceFilters(selection, "PersistentVolumeClaim", "data", nil) ||
		MatchesResourceFilters(selection, "PersistentVolumeClaim", "cache", nil) {
		t.Fatal("PVC selection must respect dependency checkboxes")
	}
}
