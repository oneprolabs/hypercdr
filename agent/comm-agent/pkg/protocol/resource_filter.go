package protocol

import (
	"slices"
	"strings"
)

// MatchesResourceFilters evaluates the object rules independently of the
// resource type and namespace filters. Exclusions take precedence.
func MatchesResourceFilters(selection ResourceSelection, kind, name string, labels map[string]string) bool {
	if selection.Mode == "all" {
		return true
	}
	for _, rule := range selection.ExcludeRules {
		if matchesResourceFilter(rule, kind, name, labels) {
			return false
		}
	}
	hasInclude := false
	for _, rule := range selection.IncludeRules {
		if rule.Mode == "label" && strings.TrimSpace(rule.Label) != "" ||
			rule.Mode == "object" && rule.Resource != "" && len(rule.Names) > 0 {
			hasInclude = true
		}
		if matchesResourceFilter(rule, kind, name, labels) {
			return true
		}
		if rule.Mode == "object" && rule.Resource != "" && len(rule.Names) > 0 {
			for _, dep := range rule.Dependencies {
				if strings.EqualFold(dep.Kind, kind) && dep.Name == name && (dep.Selected == nil || *dep.Selected) {
					return true
				}
			}
		}
	}
	return !hasInclude
}

func matchesResourceFilter(rule ResourceFilterRule, kind, name string, labels map[string]string) bool {
	switch rule.Mode {
	case "object":
		return strings.EqualFold(rule.Resource, kind) && slices.Contains(rule.Names, name)
	case "label":
		for _, pair := range strings.Split(rule.Label, ";") {
			key, value, ok := strings.Cut(pair, "=")
			key = strings.TrimSpace(key)
			current, exists := labels[key]
			if !ok || key == "" || !exists || current != strings.TrimSpace(value) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
