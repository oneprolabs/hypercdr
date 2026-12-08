package accesscontrol

import "slices"

type Permission struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Group       string `json:"group"`
	Description string `json:"description"`
}

func Catalog() []Permission {
	return []Permission{
		{Key: "resources.view", Name: "View resources", Group: "Visibility", Description: "View this organization's clusters, applications, plans, restore points, task errors and events, current health and authorized business activity."},
		{Key: "cluster.register", Name: "Register clusters", Group: "Clusters", Description: "Create installation credentials and register clusters in this organization. Subscription capacity is enforced separately."},
		{Key: "cluster.manage", Name: "Manage clusters", Group: "Clusters", Description: "Update cluster settings, cache settings, inventory, storage capability checks and cluster component upgrades."},
		{Key: "cluster.unregister", Name: "Unregister clusters", Group: "Clusters", Description: "Unregister clusters and clean up their managed resources."},
		{Key: "sync.manage", Name: "Manage Sync", Group: "Protection", Description: "Manage applications and tags, configure protection plans, and start, retry or cancel backups."},
		{Key: "drill.execute", Name: "Run Drill", Group: "Recovery", Description: "Run, retry and clean up recovery drills."},
		{Key: "recovery.execute", Name: "Run recovery", Group: "Recovery", Description: "Run production restores and takeover operations, including confirmation and retirement."},
		{Key: "backup.delete", Name: "Manage restore point retention", Group: "Protection", Description: "Delete restore points and change their retention."},
		{Key: "storage.manage", Name: "Manage object storage", Group: "Configuration", Description: "Create, edit, test and delete this organization's storage repositories."},
		{Key: "policy.manage", Name: "Manage policies", Group: "Configuration", Description: "Create, edit and delete this organization's protection policies."},
		{Key: "task.abort", Name: "Force abort tasks", Group: "Operations", Description: "Force abort tasks; the permission for the corresponding operation is also required."},
	}
}

func All() []string {
	permissions := Catalog()
	keys := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		keys = append(keys, permission.Key)
	}
	return keys
}

func Valid(keys []string) bool {
	known := All()
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		// Retired diagnostic grants are accepted from older clients but grant no access.
		if (!slices.Contains(known, key) && key != "diagnostics.manage") || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func Allows(role string, systemAdmin bool, customRoleID string, permissions []string, required string) bool {
	if systemAdmin || role == "admin" {
		return true
	}
	if role != "operator" {
		return false
	}
	if customRoleID == "" {
		return slices.Contains(All(), required)
	}
	return slices.Contains(All(), required) && slices.Contains(permissions, required)
}

// Effective removes retired or unknown grants without changing stored role records.
func Effective(keys []string) []string {
	result := []string{}
	for _, key := range keys {
		if slices.Contains(All(), key) && !slices.Contains(result, key) {
			result = append(result, key)
		}
	}
	return result
}
