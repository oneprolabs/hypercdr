package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

type snapshotStorageProof struct {
	TemporaryStorageClass string    `json:"temporaryStorageClass"`
	TemporaryFingerprint  string    `json:"temporaryFingerprint"`
	StorageClass          string    `json:"storageClass"`
	Driver                string    `json:"driver"`
	SnapshotClass         string    `json:"snapshotClass"`
	Fingerprint           string    `json:"fingerprint"`
	Status                string    `json:"status"`
	CompletedAt           time.Time `json:"completedAt"`
}

func storageProof(task store.Task) (snapshotStorageProof, bool) {
	selection, _ := task.Payload["selection"].(map[string]any)
	if stringPayload(selection, "newTemporaryClass") != "" {
		return snapshotStorageProof{}, false
	}
	storageClasses := stringSlicePayload(task.Payload, "storageClasses")
	if task.Type != "storage-validation" || task.Status != "succeeded" || !boolPayload(task.Payload, "sourceOnly") ||
		len(storageClasses) != 1 || stringPayload(selection, "namespace") == "" || stringPayload(selection, "pvc") == "" {
		return snapshotStorageProof{}, false
	}
	validation, _ := task.Payload["storageValidation"].(map[string]any)
	raw, err := json.Marshal(validation["results"])
	if err != nil {
		return snapshotStorageProof{}, false
	}
	var results []snapshotStorageProof
	if json.Unmarshal(raw, &results) != nil || len(results) != 1 {
		return snapshotStorageProof{}, false
	}
	result := results[0]
	requested := stringPayload(selection, "snapshotClass")
	requestedExisting := stringPayload(selection, "existingTemporaryClass")
	if requestedExisting != "" && (result.TemporaryStorageClass != requestedExisting || result.TemporaryFingerprint == "") {
		return snapshotStorageProof{}, false
	}
	_, customTemporary := selection["temporaryParameters"]
	if customTemporary && (result.TemporaryStorageClass == "" || result.TemporaryStorageClass == result.StorageClass || result.TemporaryFingerprint == "") {
		return snapshotStorageProof{}, false
	}
	return result, result.Status == "passed" && !result.CompletedAt.IsZero() &&
		result.StorageClass == storageClasses[0] && result.Driver != "" && result.SnapshotClass != "" &&
		(requested == "" || requested == result.SnapshotClass) && result.Fingerprint != ""
}

func (r *Router) currentSnapshotVolumes(ctx context.Context, clusterID string, namespaces []string) ([]protocol.NamedCapabilityInventory, error) {
	conn, _ := r.hub.get(clusterID)
	if !r.hub.supportsSnapshotStorageSelection(clusterID, conn) {
		return nil, fmt.Errorf("Upgrade the cluster Agent to load CSI snapshot storage settings.")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	type pendingCheck struct{ namespace, requestID string }
	pending := make([]pendingCheck, 0, len(namespaces))
	defer func() {
		r.inventoryMu.Lock()
		defer r.inventoryMu.Unlock()
		for _, check := range pending {
			delete(r.inventory, agentRequestKey(clusterID, check.requestID))
		}
	}()
	for _, namespace := range namespaces {
		id, messageID := store.NewPublicID(), store.NewPublicID()
		now := time.Now().UTC()
		pending = append(pending, pendingCheck{namespace, id})
		r.setInventoryRequestStatus(inventoryRequestStatus{RequestID: id, MessageID: messageID, ClusterID: clusterID, Scope: protocol.SnapshotStorageInventoryScope, Namespace: namespace, Status: "pending", CreatedAt: now})
		err := r.writeAgentMessage(conn, protocol.Message[protocol.InventoryRequestPayload]{
			Version: protocol.Version, MessageID: messageID, MessageKind: protocol.MessageKindRequest,
			Type: protocol.MessagePlatformInventoryRequest, ClusterID: clusterID, Timestamp: now,
			Payload: protocol.InventoryRequestPayload{RequestID: id, Scope: protocol.SnapshotStorageInventoryScope, Namespace: namespace, Reason: "snapshot_storage_check"},
		})
		if err != nil {
			return nil, fmt.Errorf("request current storage for %s: %w", namespace, err)
		}
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	volumes := []protocol.NamedCapabilityInventory{}
	for _, check := range pending {
		for {
			status, _ := r.getInventoryRequestStatus(clusterID, check.requestID)
			if status.Status == "succeeded" {
				result := status.SnapshotCheck
				if result == nil || result.Error != "" || result.Namespace != check.namespace {
					return nil, fmt.Errorf("incomplete PVC inventory for %s", check.namespace)
				}
				volumes = append(volumes, result.Volumes...)
				break
			}
			if status.Status != "pending" {
				return nil, fmt.Errorf("could not read PVC inventory for %s", check.namespace)
			}
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("waiting for PVC inventory for %s: %w", check.namespace, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	return volumes, nil
}

func snapshotStorageMatches(proof snapshotStorageProof, volume protocol.NamedCapabilityInventory) bool {
	var candidates map[string]string
	if proof.TemporaryFingerprint != "" {
		var temporary map[string]string
		if json.Unmarshal([]byte(volume.Fields["temporaryStorageCandidates"]), &temporary) != nil || temporary[proof.TemporaryStorageClass] != proof.TemporaryFingerprint {
			return false
		}
	}
	return proof.StorageClass == volume.Fields["storageClass"] && proof.Driver == volume.Driver &&
		json.Unmarshal([]byte(volume.Fields["snapshotStorageCandidates"]), &candidates) == nil &&
		proof.Fingerprint != "" && candidates[proof.SnapshotClass] == proof.Fingerprint
}

func (r *Router) saveSnapshotStorage(ctx context.Context, cluster store.Cluster, taskID string) error {
	task, found, err := r.store.GetTask(taskID)
	if err != nil || !found || task.ClusterID != cluster.ID || task.TenantID != cluster.TenantID {
		return fmt.Errorf("storage validation result is unavailable")
	}
	proof, passed := storageProof(task)
	if !passed {
		return fmt.Errorf("snapshot storage validation has not passed")
	}
	selection, _ := task.Payload["selection"].(map[string]any)
	namespace := stringPayload(selection, "namespace")
	if namespace == "" {
		return fmt.Errorf("storage validation has no source PVC")
	}
	volumes, err := r.currentSnapshotVolumes(ctx, cluster.ID, []string{namespace})
	if err != nil {
		return err
	}
	for _, volume := range volumes {
		if volume.Name != stringPayload(selection, "pvc") || !snapshotStorageMatches(proof, volume) {
			continue
		}
		if stringPayload(task.Payload, "snapshotStorageSavedAt") != "" {
			return nil
		}
		if err := r.store.EnableSnapshotStorageValidation(ctx, cluster.TenantID, cluster.ID, task.ID); err == nil {
			return nil
		}
		return fmt.Errorf("could not save storage validation result")
	}
	return fmt.Errorf("storage configuration for %s changed; run the check again", proof.StorageClass)
}

func (r *Router) resetSnapshotStorage(ctx context.Context, cluster store.Cluster, taskID string, precheck bool) error {
	r.snapshotPlanMu.Lock()
	defer r.snapshotPlanMu.Unlock()
	task, found, err := r.store.GetTask(taskID)
	if err != nil || !found || task.ClusterID != cluster.ID || task.TenantID != cluster.TenantID ||
		stringPayload(task.Payload, "snapshotStorageSavedAt") == "" {
		return fmt.Errorf("saved storage configuration is unavailable; refresh and try again")
	}
	proof, valid := storageProof(task)
	if !valid {
		return fmt.Errorf("saved storage configuration is unavailable; refresh and try again")
	}
	plans, err := r.store.ListProtectionPlans(cluster.ID)
	if err != nil {
		return fmt.Errorf("unable to check protection plan usage; try again")
	}
	namespaces := map[string]struct{}{}
	for _, plan := range plans {
		if plan.TenantID != cluster.TenantID || !plan.DataProtection.SnapshotStorageRequired ||
			!protocol.IncludesSnapshotPVCs(protocolResourceSelection(plan.ResourceSelection), plan.IncludedResources, plan.ExcludedResources) {
			continue
		}
		names, err := r.protectionPlanNamespaces(plan)
		if err != nil {
			return fmt.Errorf("unable to check protection plan usage; try again")
		}
		for _, name := range names {
			namespaces[name] = struct{}{}
		}
	}
	if len(namespaces) > 0 {
		names := make([]string, 0, len(namespaces))
		for name := range namespaces {
			names = append(names, name)
		}
		sort.Strings(names)
		volumes, err := r.currentSnapshotVolumes(ctx, cluster.ID, names)
		if err != nil {
			return fmt.Errorf("unable to verify protection plan usage; check that the cluster Agent is online and try again")
		}
		for _, volume := range volumes {
			if volume.Fields["storageClass"] == proof.StorageClass && volume.Driver == proof.Driver {
				return fmt.Errorf("Cannot reset this configuration because a backup plan in namespace %s uses it. Change the snapshot or backup storage class, then select Apply.", volume.Fields["namespace"])
			}
		}
	}
	if precheck {
		return nil
	}
	return r.store.ClearSnapshotStorageValidation(ctx, cluster.TenantID, cluster.ID, taskID, proof.StorageClass, proof.Driver)
}

func (r *Router) savedSnapshotStorage(tenantID, clusterID string) (map[[2]string]snapshotStorageProof, error) {
	tasks, err := r.store.ListTasksFiltered(store.TaskFilter{TenantID: tenantID, ClusterID: clusterID, Types: []string{"storage-validation"}, Statuses: []string{"succeeded"}})
	if err != nil {
		return nil, err
	}
	result := map[[2]string]snapshotStorageProof{}
	savedAt := map[[2]string]time.Time{}
	for _, task := range tasks {
		when, err := time.Parse(time.RFC3339Nano, stringPayload(task.Payload, "snapshotStorageSavedAt"))
		if err != nil {
			continue
		}
		proof, ok := storageProof(task)
		key := [2]string{proof.StorageClass, proof.Driver}
		if ok && when.After(savedAt[key]) {
			result[key], savedAt[key] = proof, when
		}
	}
	return result, nil
}

func (r *Router) validateProtectionSnapshotStorage(ctx context.Context, input store.ProtectionPlanInput, namespaces map[string]struct{}) error {
	conn, _ := r.hub.get(input.SourceClusterID)
	if !r.hub.supportsSnapshotStorageSelection(input.SourceClusterID, conn) || !r.hub.supportsSnapshotBackup(input.SourceClusterID) {
		return fmt.Errorf("connect an upgraded communication Agent with snapshot backup support")
	}
	if !protocol.IncludesSnapshotPVCs(protocolResourceSelection(input.ResourceSelection), input.IncludedResources, input.ExcludedResources) {
		return nil
	}
	names := make([]string, 0, len(namespaces))
	for namespace := range namespaces {
		names = append(names, namespace)
	}
	sort.Strings(names)
	volumes, err := r.currentSnapshotVolumes(ctx, input.SourceClusterID, names)
	if err != nil {
		return err
	}
	saved, err := r.savedSnapshotStorage(firstNonEmptyString(input.TenantID, store.DefaultTenantID), input.SourceClusterID)
	if err != nil {
		return err
	}
	return validateSnapshotStorageScope(volumes, saved)
}

func validateSnapshotStorageScope(volumes []protocol.NamedCapabilityInventory, saved map[[2]string]snapshotStorageProof) error {
	var pending []string
	used := map[string]snapshotStorageProof{}
	temporary := map[string]string{}
	for _, volume := range volumes {
		class := volume.Fields["storageClass"]
		proof := saved[[2]string{class, volume.Driver}]
		if !snapshotStorageMatches(proof, volume) {
			pending = append(pending, fmt.Sprintf("%s/%s (storage class %s, CSI driver %s)", volume.Fields["namespace"], volume.Name, class, volume.Driver))
			continue
		}
		if previous, ok := used[volume.Driver]; ok && previous.SnapshotClass != proof.SnapshotClass {
			return fmt.Errorf("storage classes %s and %s select different snapshot classes for CSI driver %s", previous.StorageClass, proof.StorageClass, volume.Driver)
		}
		target := firstNonEmptyString(proof.TemporaryStorageClass, class)
		if previous := temporary[class]; previous != "" && previous != target {
			return fmt.Errorf("storage class %s selects different backup temporary StorageClasses", class)
		}
		temporary[class] = target
		used[volume.Driver] = proof
	}
	if len(pending) > 0 {
		return fmt.Errorf("snapshot storage is not ready for %s", strings.Join(pending, ", "))
	}
	return nil
}

func (r *Router) snapshotStorageForBackup(task store.Task) ([]protocol.SnapshotStorageConfiguration, error) {
	conn, _ := r.hub.get(task.ClusterID)
	if !r.hub.supportsSnapshotStorageSelection(task.ClusterID, conn) {
		return nil, fmt.Errorf("upgrade the communication Agent before running this snapshot backup")
	}
	saved, err := r.savedSnapshotStorage(task.TenantID, task.ClusterID)
	if err != nil {
		return nil, err
	}
	configurations := make([]protocol.SnapshotStorageConfiguration, 0, len(saved))
	for _, proof := range saved {
		configurations = append(configurations, protocol.SnapshotStorageConfiguration{StorageClass: proof.StorageClass, Driver: proof.Driver, SnapshotClass: proof.SnapshotClass, Fingerprint: proof.Fingerprint, TemporaryStorageClass: proof.TemporaryStorageClass, TemporaryFingerprint: proof.TemporaryFingerprint})
	}
	sort.Slice(configurations, func(i, j int) bool {
		if configurations[i].StorageClass == configurations[j].StorageClass {
			return configurations[i].Driver < configurations[j].Driver
		}
		return configurations[i].StorageClass < configurations[j].StorageClass
	})
	return configurations, nil
}
