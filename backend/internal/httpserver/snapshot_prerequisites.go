package httpserver

import (
	"strconv"
	"time"

	"hypercdr-platform/platform/backend/internal/protocol"
)

// A check belongs to one request, not the mutable cluster inventory. Agent
// timestamps are intentionally not used to decide whether its data is valid.
type snapshotPrerequisiteCheck struct {
	Namespace string                              `json:"namespace"`
	Status    string                              `json:"status"`
	Volumes   []protocol.NamedCapabilityInventory `json:"volumes"`
	Error     string                              `json:"error,omitempty"`
}

func snapshotCheckFromReport(namespace string, payload protocol.InventoryReportPayload) *snapshotPrerequisiteCheck {
	check := &snapshotPrerequisiteCheck{Namespace: namespace, Status: "error", Volumes: []protocol.NamedCapabilityInventory{}, Error: "Snapshot inventory is incomplete. Check Agent permissions and retry detection."}
	if namespace == "" || payload.Namespace != namespace || (payload.Scope != "capabilities" && payload.Scope != protocol.SnapshotStorageInventoryScope) {
		return check
	}
	markers := []protocol.NamedCapabilityInventory{}
	for _, item := range payload.Capabilities {
		if item.Fields["namespace"] != namespace {
			continue
		}
		if item.Type == "CSISnapshotNamespaceInventory" && item.Name == namespace {
			markers = append(markers, item)
		}
		if item.Type == "CSISnapshotVolumePrerequisite" {
			fields := make(map[string]string, len(item.Fields))
			for key, value := range item.Fields {
				fields[key] = value
			}
			item.Fields = fields
			check.Volumes = append(check.Volumes, item)
		}
	}
	if len(markers) != 1 {
		check.Volumes = []protocol.NamedCapabilityInventory{}
		return check
	}
	count, err := strconv.Atoi(markers[0].Fields["volumeCount"])
	if err != nil || strconv.Itoa(count) != markers[0].Fields["volumeCount"] || count < 0 || count != len(check.Volumes) || markers[0].Fields["complete"] != "true" {
		check.Volumes = []protocol.NamedCapabilityInventory{}
		return check
	}
	names, uids := map[string]bool{}, map[string]bool{}
	status := "configured"
	for _, volume := range check.Volumes {
		uid := volume.Fields["uid"]
		if volume.Name == "" || uid == "" || names[volume.Name] || uids[uid] {
			check.Volumes = []protocol.NamedCapabilityInventory{}
			return check
		}
		names[volume.Name], uids[uid] = true, true
		switch volume.Fields["status"] {
		case "configured":
		case "unsupported":
			if status != "error" {
				status = "unsupported"
			}
		default:
			status = "error"
		}
	}
	check.Status, check.Error = status, ""
	return check
}

func snapshotCheckAt(status inventoryRequestStatus, now time.Time) *snapshotPrerequisiteCheck {
	if status.SnapshotCheck == nil {
		return nil
	}
	if status.Status != "succeeded" || status.CompletedAt.IsZero() || now.Sub(status.CompletedAt) < 0 || now.Sub(status.CompletedAt) > 2*time.Minute {
		return &snapshotPrerequisiteCheck{Namespace: status.Namespace, Status: "error", Volumes: []protocol.NamedCapabilityInventory{}, Error: "Snapshot detection has expired. Retry detection."}
	}
	return status.SnapshotCheck
}
