package protocol

import "slices"

const SnapshotStorageInventoryScope = "snapshot-storage"

const SnapshotTemporaryStorageAnnotation = "hypercdr.io/snapshot-temporary-storage-v1"

const SnapshotStorageSelectionAnnotation = "hypercdr.io/snapshot-storage-selection-v1"

// IncludesSnapshotPVCs reflects the resource type selection used by Velero.
func IncludesSnapshotPVCs(selection ResourceSelection, included, excluded []string) bool {
	hasPVC := func(values []string) bool {
		return slices.Contains(values, "persistentvolumeclaims") || slices.Contains(values, "pvc") || slices.Contains(values, "*")
	}
	switch selection.Mode {
	case "custom":
		return hasPVC(selection.NamespaceScoped)
	case "exclude":
		return !hasPVC(selection.NamespaceScoped)
	default:
		return (len(included) == 0 || hasPVC(included)) && !hasPVC(excluded)
	}
}
